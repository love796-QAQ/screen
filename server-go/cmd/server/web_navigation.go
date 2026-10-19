package main

import (
	"reflect"
	"sort"
	"strings"

	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/parser"
	"github.com/dop251/goja/token"
)

const remoteNavigationMapper = "window.__remoteOpsMapNavigation("

type navigationSourceEdit struct {
	index     int
	text      string
	spanStart int
	spanEnd   int
	closing   bool
}

type navigationLexToken struct {
	text        string
	start, end  int
	word        bool
	stringValue bool
	lineBefore  bool
}

// rewriteNavigationJS wraps explicit browser-location destinations with the
// proxy's runtime URL mapper. It parses only; the JavaScript is never run.
// Source edits are insertions around AST expression ranges, so original
// whitespace, comments, and literals remain untouched.
func rewriteNavigationJS(source []byte) []byte {
	parseSource, importedShadow := maskNavigationModuleSyntax(source)
	if importedShadow {
		return source
	}
	program, err := parser.ParseFile(nil, "", parseSource, 0, parser.WithDisableSourceMaps)
	if err != nil || program == nil {
		return source
	}

	var edits []navigationSourceEdit
	wrap := func(expr ast.Expression, kind string) {
		if expr == nil {
			return
		}
		start, end := int(expr.Idx0())-1, int(expr.Idx1())-1
		if start < 0 || end < start || end > len(source) {
			return
		}
		suffix := ")"
		if kind == "pathname" {
			suffix = `,"pathname")`
		}
		edits = append(edits,
			navigationSourceEdit{index: start, text: remoteNavigationMapper, spanStart: start, spanEnd: end},
			navigationSourceEdit{index: end, text: suffix, spanStart: start, spanEnd: end, closing: true},
		)
	}

	topLevelShadow := navigationProgramShadowsGlobals(program)
	var shadowedFunctionRanges [][2]int
	visitNavigationAST(reflect.ValueOf(program), make(map[ast.Node]struct{}), func(node ast.Node) {
		if fn, ok := node.(*ast.FunctionLiteral); ok && navigationFunctionShadowsGlobals(fn) {
			if span, ok := navigationNodeRange(fn, len(source)); ok {
				shadowedFunctionRanges = append(shadowedFunctionRanges, span)
			}
		}
		if fn, ok := node.(*ast.ArrowFunctionLiteral); ok && navigationFunctionShadowsGlobals(fn) {
			if span, ok := navigationNodeRange(fn, len(source)); ok {
				shadowedFunctionRanges = append(shadowedFunctionRanges, span)
			}
		}
		if class, ok := node.(*ast.ClassLiteral); ok && navigationFunctionShadowsGlobals(class) {
			if span, ok := navigationNodeRange(class, len(source)); ok {
				shadowedFunctionRanges = append(shadowedFunctionRanges, span)
			}
		}
		if method, ok := node.(*ast.MethodDefinition); ok && navigationFunctionShadowsGlobals(method.Body) {
			if span, ok := navigationNodeRange(method, len(source)); ok {
				shadowedFunctionRanges = append(shadowedFunctionRanges, span)
			}
		}
	})
	visitNavigationAST(reflect.ValueOf(program), make(map[ast.Node]struct{}), func(node ast.Node) {
		if topLevelShadow || inNavigationShadowRange(node, shadowedFunctionRanges) {
			return
		}
		switch node := node.(type) {
		case *ast.AssignExpression:
			if node.Operator == token.ASSIGN && isNavigationTarget(node.Left) {
				kind := ""
				if isPathnameTarget(node.Left) {
					kind = "pathname"
				}
				wrap(node.Right, kind)
			}
		case *ast.CallExpression:
			if len(node.ArgumentList) == 0 {
				return
			}
			method, receiver, ok := navigationMethod(node.Callee)
			if ok && (method == "assign" || method == "replace") && isLocationObject(receiver) {
				wrap(node.ArgumentList[0], "")
			}
		}
	})

	if len(edits) == 0 {
		return source
	}
	sort.SliceStable(edits, func(i, j int) bool {
		if edits[i].index != edits[j].index {
			return edits[i].index < edits[j].index
		}
		if edits[i].closing != edits[j].closing {
			// Close completed expressions before opening an adjacent one.
			return edits[i].closing
		}
		if edits[i].closing {
			// At a shared end offset, close the innermost (latest start) first.
			return edits[i].spanStart > edits[j].spanStart
		}
		// At a shared start offset, open the outermost (widest) first.
		return edits[i].spanEnd > edits[j].spanEnd
	})
	var result []byte
	result = make([]byte, 0, len(source)+len(edits)*len(remoteNavigationMapper))
	last := 0
	for i := 0; i < len(edits); {
		index := edits[i].index
		result = append(result, source[last:index]...)
		for i < len(edits) && edits[i].index == index {
			result = append(result, edits[i].text...)
			i++
		}
		last = index
	}
	result = append(result, source[last:]...)
	return result
}

// maskNavigationModuleSyntax removes static module declarations from a copy
// used only by the parser. Replacements preserve byte and newline positions,
// so AST offsets still address the original bytes. Dynamic import() and
// import.meta are left in place.
func maskNavigationModuleSyntax(source []byte) ([]byte, bool) {
	tokens := lexNavigationSource(source)
	if len(tokens) == 0 {
		return source, false
	}
	masked := append([]byte(nil), source...)
	changed := false
	importedShadow := false
	parenDepth, bracketDepth, braceDepth := 0, 0, 0
	statementStart := true
	var previous *navigationLexToken
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		atTopLevel := parenDepth == 0 && bracketDepth == 0 && braceDepth == 0
		if atTopLevel && tok.lineBefore && previous != nil && canEndNavigationStatement(*previous) {
			statementStart = true
		}
		if atTopLevel && statementStart && tok.word && (tok.text == "import" || tok.text == "export") {
			if tok.text == "import" && i+1 < len(tokens) && (tokens[i+1].text == "(" || tokens[i+1].text == ".") {
				// Runtime imports are expressions, not module declarations.
			} else if tok.text == "import" {
				if end := navigationImportEnd(tokens, i); end > i {
					for tokenIndex := i + 1; tokenIndex < end; tokenIndex++ {
						if tokens[tokenIndex].word && navigationShadowWord(tokens[tokenIndex].text) {
							importedShadow = true
						}
					}
					maskNavigationBytes(masked, tok.start, tokens[end-1].end)
					changed = true
					i = end - 1
					statementStart = true
					previous = nil
					continue
				}
			} else if i+1 < len(tokens) {
				next := tokens[i+1]
				switch next.text {
				case "default":
					maskNavigationBytes(masked, tok.start, tok.end)
					// A sequence-expression prefix keeps default arrows and
					// anonymous function/class expressions parseable.
					maskNavigationBytes(masked, next.start, next.end)
					copy(masked[next.start:next.end], "0,"+strings.Repeat(" ", next.end-next.start-2))
					changed = true
				case "{", "*":
					if end := navigationExportListEnd(tokens, i); end > i {
						maskNavigationBytes(masked, tok.start, tokens[end-1].end)
						changed = true
						i = end - 1
						statementStart = true
						previous = nil
						continue
					}
				default:
					// `export const/function/class ...` becomes an ordinary
					// declaration in the parser-only copy.
					maskNavigationBytes(masked, tok.start, tok.end)
					changed = true
				}
			}
		}
		switch tok.text {
		case "(":
			parenDepth++
		case ")":
			if parenDepth > 0 {
				parenDepth--
			}
		case "[":
			bracketDepth++
		case "]":
			if bracketDepth > 0 {
				bracketDepth--
			}
		case "{":
			braceDepth++
		case "}":
			if braceDepth > 0 {
				braceDepth--
			}
		}
		statementStart = atTopLevel && tok.text == ";"
		previous = &tokens[i]
	}
	if !changed {
		return source, importedShadow
	}
	return masked, importedShadow
}

func maskNavigationBytes(source []byte, start, end int) {
	if start < 0 {
		start = 0
	}
	if end > len(source) {
		end = len(source)
	}
	for i := start; i < end; i++ {
		if source[i] != '\n' && source[i] != '\r' {
			source[i] = ' '
		}
	}
}

func canEndNavigationStatement(tok navigationLexToken) bool {
	return tok.word || tok.stringValue || tok.text == ")" || tok.text == "]" || tok.text == "}" || tok.text == "++" || tok.text == "--"
}

func navigationImportEnd(tokens []navigationLexToken, start int) int {
	stringIndex := -1
	if start+1 < len(tokens) && tokens[start+1].stringValue {
		stringIndex = start + 1
	} else {
		for i := start + 1; i+1 < len(tokens); i++ {
			if tokens[i].text == "from" && tokens[i+1].stringValue {
				stringIndex = i + 1
				break
			}
		}
	}
	if stringIndex < 0 {
		return 0
	}
	return navigationModuleTail(tokens, stringIndex+1)
}

func navigationExportListEnd(tokens []navigationLexToken, start int) int {
	if start+1 >= len(tokens) {
		return 0
	}
	i := start + 1
	if tokens[i].text == "{" {
		depth := 1
		i++
		for i < len(tokens) && depth > 0 {
			switch tokens[i].text {
			case "{":
				depth++
			case "}":
				depth--
			}
			i++
		}
		if depth != 0 {
			return 0
		}
		if i < len(tokens) && tokens[i].text == "from" && i+1 < len(tokens) && tokens[i+1].stringValue {
			return navigationModuleTail(tokens, i+2)
		}
		if i < len(tokens) && tokens[i].text == ";" {
			i++
		}
		return i
	}
	for i < len(tokens) {
		if tokens[i].text == "from" && i+1 < len(tokens) && tokens[i+1].stringValue {
			return navigationModuleTail(tokens, i+2)
		}
		if tokens[i].text == ";" {
			return i + 1
		}
		if tokens[i].lineBefore && canEndNavigationStatement(tokens[i-1]) {
			return i
		}
		i++
	}
	return len(tokens)
}

func navigationModuleTail(tokens []navigationLexToken, next int) int {
	if next < len(tokens) && (tokens[next].text == "with" || tokens[next].text == "assert") && next+1 < len(tokens) && tokens[next+1].text == "{" {
		i, depth := next+1, 0
		for ; i < len(tokens); i++ {
			if tokens[i].text == "{" {
				depth++
			} else if tokens[i].text == "}" {
				depth--
				if depth == 0 {
					i++
					break
				}
			}
		}
		next = i
	}
	if next < len(tokens) && tokens[next].text == ";" {
		next++
	}
	return next
}

func lexNavigationSource(source []byte) []navigationLexToken {
	var tokens []navigationLexToken
	i := 0
	lineBefore := false
	previous := ""
	for i < len(source) {
		c := source[i]
		if isNavigationSpace(c) {
			if c == '\n' || c == '\r' {
				lineBefore = true
			}
			i++
			continue
		}
		if c == '/' && i+1 < len(source) && source[i+1] == '/' {
			i += 2
			for i < len(source) && source[i] != '\n' && source[i] != '\r' {
				i++
			}
			lineBefore = true
			continue
		}
		if c == '/' && i+1 < len(source) && source[i+1] == '*' {
			i += 2
			for i+1 < len(source) && !(source[i] == '*' && source[i+1] == '/') {
				if source[i] == '\n' || source[i] == '\r' {
					lineBefore = true
				}
				i++
			}
			if i+1 < len(source) {
				i += 2
			}
			continue
		}
		start := i
		word, stringValue := false, false
		switch {
		case c == '\'' || c == '"':
			i = skipNavigationQuoted(source, i, c)
			stringValue = true
		case c == '`':
			i = skipNavigationTemplate(source, i)
		case c == '/' && navigationRegexMayStart(previous):
			i = skipNavigationRegexp(source, i)
		case isNavigationIdentStart(c):
			i++
			for i < len(source) && isNavigationIdentPart(source[i]) {
				i++
			}
			word = true
		default:
			i++
			if i < len(source) && ((c == '=' && (source[i] == '=' || source[i] == '>')) || (c == '&' && source[i] == '&') || (c == '|' && source[i] == '|') || (c == '?' && source[i] == '.') || (c == '+' && source[i] == '+') || (c == '-' && source[i] == '-')) {
				i++
			}
		}
		token := navigationLexToken{text: string(source[start:i]), start: start, end: i, word: word, stringValue: stringValue, lineBefore: lineBefore}
		tokens = append(tokens, token)
		previous = token.text
		lineBefore = false
	}
	return tokens
}

func isNavigationSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
}
func isNavigationIdentStart(c byte) bool {
	return c == '_' || c == '$' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}
func isNavigationIdentPart(c byte) bool { return isNavigationIdentStart(c) || c >= '0' && c <= '9' }

func skipNavigationQuoted(source []byte, start int, quote byte) int {
	for i := start + 1; i < len(source); i++ {
		if source[i] == '\\' {
			i++
		} else if source[i] == quote || source[i] == '\n' || source[i] == '\r' {
			return i + 1
		}
	}
	return len(source)
}

func skipNavigationTemplate(source []byte, start int) int {
	for i := start + 1; i < len(source); i++ {
		if source[i] == '\\' {
			i++
		} else if source[i] == '`' {
			return i + 1
		} else if source[i] == '$' && i+1 < len(source) && source[i+1] == '{' {
			i = skipNavigationTemplateExpression(source, i+2) - 1
		}
	}
	return len(source)
}

func skipNavigationTemplateExpression(source []byte, start int) int {
	depth := 1
	for i := start; i < len(source); i++ {
		switch source[i] {
		case '\'', '"':
			i = skipNavigationQuoted(source, i, source[i]) - 1
		case '`':
			i = skipNavigationTemplate(source, i) - 1
		case '/':
			if i+1 < len(source) && source[i+1] == '/' {
				for i < len(source) && source[i] != '\n' && source[i] != '\r' {
					i++
				}
			} else if i+1 < len(source) && source[i+1] == '*' {
				i += 2
				for i+1 < len(source) && !(source[i] == '*' && source[i+1] == '/') {
					i++
				}
				i++
			}
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(source)
}

func navigationRegexMayStart(previous string) bool {
	if previous == "" {
		return true
	}
	switch previous {
	case "(", "[", "{", "=", ":", ",", ";", "!", "?", "=>", "&&", "||", "??", "return", "throw", "case", "delete", "void", "typeof", "instanceof", "in", "of", "yield", "await":
		return true
	default:
		return false
	}
}

func skipNavigationRegexp(source []byte, start int) int {
	class := false
	for i := start + 1; i < len(source); i++ {
		switch source[i] {
		case '\\':
			i++
		case '[':
			class = true
		case ']':
			class = false
		case '/':
			if !class {
				i++
				for i < len(source) && isNavigationIdentPart(source[i]) {
					i++
				}
				return i
			}
		case '\n', '\r':
			return start + 1
		}
	}
	return start + 1
}

func navigationProgramShadowsGlobals(program *ast.Program) bool {
	return navigationScopeHasShadow(reflect.ValueOf(program), make(map[uintptr]struct{}), true)
}

// A shadow anywhere in a function causes that whole function to be skipped.
// This deliberately favors missed rewrites over changing a locally bound
// location/window/document/self/top/parent value.
func navigationFunctionShadowsGlobals(scope ast.Node) bool {
	return navigationScopeHasShadow(reflect.ValueOf(scope), make(map[uintptr]struct{}), false)
}

func navigationScopeHasShadow(value reflect.Value, seen map[uintptr]struct{}, stopNestedScopes bool) bool {
	if !value.IsValid() {
		return false
	}
	for {
		if value.Kind() == reflect.Interface {
			if value.IsNil() {
				return false
			}
			value = value.Elem()
			continue
		}
		if value.Kind() != reflect.Pointer {
			break
		}
		if value.IsNil() {
			return false
		}
		if value.CanInterface() {
			if node, ok := value.Interface().(ast.Node); ok {
				address := value.Pointer()
				if _, visited := seen[address]; visited {
					return false
				}
				seen[address] = struct{}{}
				switch node := node.(type) {
				case *ast.ForDeclaration:
					if navigationBindingShadowsGlobals(node.Target) {
						return true
					}
				case *ast.CatchStatement:
					if navigationBindingShadowsGlobals(node.Parameter) {
						return true
					}
				case *ast.FunctionDeclaration:
					if navigationIdentifierShadowsGlobals(node.Function.Name) {
						return true
					}
				case *ast.ClassDeclaration:
					if navigationIdentifierShadowsGlobals(node.Class.Name) {
						return true
					}
				case *ast.FunctionLiteral:
					if navigationIdentifierShadowsGlobals(node.Name) {
						return true
					}
				case *ast.ClassLiteral:
					if navigationIdentifierShadowsGlobals(node.Name) {
						return true
					}
				}
				if stopNestedScopes {
					switch node.(type) {
					case *ast.FunctionLiteral, *ast.ArrowFunctionLiteral, *ast.ClassLiteral:
						return false
					}
				}
			}
		}
		value = value.Elem()
	}
	if !value.IsValid() || value.Kind() != reflect.Struct || value.Type().PkgPath() != "github.com/dop251/goja/ast" {
		if value.IsValid() && (value.Kind() == reflect.Slice || value.Kind() == reflect.Array) {
			for i := 0; i < value.Len(); i++ {
				if navigationScopeHasShadow(value.Index(i), seen, stopNestedScopes) {
					return true
				}
			}
		}
		return false
	}
	if value.Type().Name() == "Binding" {
		target := value.FieldByName("Target")
		if target.IsValid() && target.CanInterface() {
			if expression, ok := target.Interface().(ast.Expression); ok && navigationBindingShadowsGlobals(expression) {
				return true
			}
		}
	}
	for i := 0; i < value.NumField(); i++ {
		if navigationScopeHasShadow(value.Field(i), seen, stopNestedScopes) {
			return true
		}
	}
	return false
}

func navigationIdentifierShadowsGlobals(identifier *ast.Identifier) bool {
	if identifier == nil {
		return false
	}
	return navigationShadowWord(identifier.Name.String())
}

func navigationShadowWord(name string) bool {
	switch name {
	case "location", "window", "document", "self", "top", "parent":
		return true
	default:
		return false
	}
}

func navigationBindingShadowsGlobals(target ast.Expression) bool {
	switch target := target.(type) {
	case *ast.Identifier:
		return navigationIdentifierShadowsGlobals(target)
	case *ast.ArrayPattern:
		for _, element := range target.Elements {
			if navigationBindingShadowsGlobals(element) {
				return true
			}
		}
		return navigationBindingShadowsGlobals(target.Rest)
	case *ast.ObjectPattern:
		for _, property := range target.Properties {
			switch property := property.(type) {
			case *ast.PropertyShort:
				if navigationIdentifierShadowsGlobals(&property.Name) {
					return true
				}
			case *ast.PropertyKeyed:
				if navigationBindingShadowsGlobals(property.Value) {
					return true
				}
			case *ast.SpreadElement:
				if navigationBindingShadowsGlobals(property.Expression) {
					return true
				}
			}
		}
		return navigationBindingShadowsGlobals(target.Rest)
	case *ast.SpreadElement:
		return navigationBindingShadowsGlobals(target.Expression)
	default:
		return false
	}
}

func inNavigationShadowRange(node ast.Node, ranges [][2]int) bool {
	index := int(node.Idx0()) - 1
	for _, span := range ranges {
		if index >= span[0] && index < span[1] {
			return true
		}
	}
	return false
}

func navigationNodeRange(node ast.Node, sourceLength int) ([2]int, bool) {
	start, end := int(node.Idx0())-1, int(node.Idx1())-1
	return [2]int{start, end}, start >= 0 && end >= start && end <= sourceLength
}

// visitNavigationAST walks the Goja AST structurally. AST fields form a tree;
// reflecting over the node structs avoids depending on an exported walker API.
func visitNavigationAST(value reflect.Value, seen map[ast.Node]struct{}, visit func(ast.Node)) {
	if !value.IsValid() {
		return
	}
	for value.Kind() == reflect.Interface || value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return
		}
		if value.CanInterface() {
			if node, ok := value.Interface().(ast.Node); ok {
				if _, visited := seen[node]; !visited {
					seen[node] = struct{}{}
					visit(node)
				}
			}
		}
		value = value.Elem()
	}
	if !value.IsValid() {
		return
	}
	switch value.Kind() {
	case reflect.Struct:
		// Only descend into Goja's AST package structs. In particular, do not
		// inspect Program.File or other parser/source metadata objects.
		if value.Type().PkgPath() != "github.com/dop251/goja/ast" {
			return
		}
		for i := 0; i < value.NumField(); i++ {
			visitNavigationAST(value.Field(i), seen, visit)
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < value.Len(); i++ {
			visitNavigationAST(value.Index(i), seen, visit)
		}
	}
}

func isNavigationTarget(expr ast.Expression) bool {
	if isLocationObject(expr) {
		return true
	}
	base, property, ok := navigationMember(expr)
	if !ok || (property != "href" && property != "pathname") {
		return false
	}
	return isLocationObject(base)
}

func isPathnameTarget(expr ast.Expression) bool {
	base, property, ok := navigationMember(expr)
	return ok && property == "pathname" && isLocationObject(base)
}

func isLocationObject(expr ast.Expression) bool {
	if id, ok := expr.(*ast.Identifier); ok {
		return id.Name.String() == "location"
	}
	globalExpr, property, ok := navigationMember(expr)
	if !ok || property != "location" {
		return false
	}
	global, ok := globalExpr.(*ast.Identifier)
	if !ok {
		return false
	}
	switch global.Name.String() {
	case "window", "document", "top", "parent", "self":
		return true
	default:
		return false
	}
}

func navigationMethod(expr ast.Expression) (string, ast.Expression, bool) {
	receiver, method, ok := navigationMember(expr)
	return method, receiver, ok
}

func navigationMember(expr ast.Expression) (ast.Expression, string, bool) {
	switch expr := expr.(type) {
	case *ast.DotExpression:
		return expr.Left, expr.Identifier.Name.String(), true
	case *ast.BracketExpression:
		member, ok := expr.Member.(*ast.StringLiteral)
		if !ok {
			return nil, "", false
		}
		return expr.Left, member.Value.String(), true
	default:
		return nil, "", false
	}
}
