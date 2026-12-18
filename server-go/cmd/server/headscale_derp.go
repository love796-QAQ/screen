package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const derpMetadataPrefix = "# screen-derp-v1 "
const derpFileLimit = 256 << 10

var derpMapMu sync.Mutex
var derpCodePattern = regexp.MustCompile("^[a-z][a-z0-9-]{0,31}$")
var derpDNSLabel = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")

type derpRegion struct {
	ID       int    `json:"id"`
	Code     string `json:"code"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	IPv4     string `json:"ipv4,omitempty"`
	DERPPort int    `json:"derpPort"`
	STUNPort int    `json:"stunPort"`
}

type derpState struct {
	Enabled   bool         `json:"enabled"`
	Revision  uint64       `json:"revision"`
	Phase     string       `json:"phase"`
	Active    []derpRegion `json:"active"`
	Previous  []derpRegion `json:"previous"`
	Candidate []derpRegion `json:"candidate"`
	Evidence  string       `json:"evidence"`
	Inactive  []derpRegion `json:"inactive,omitempty"`
	EnabledAt int64        `json:"enabledAt,omitempty"`
}

type derpChange struct {
	Action    string       `json:"action"`
	Revision  uint64       `json:"revision"`
	Regions   []derpRegion `json:"regions"`
	ID        int          `json:"id"`
	Confirmed bool         `json:"confirmed"`
}

func validDERPHost(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if !derpDNSLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func validateDERPRegions(regions []derpRegion) error {
	if len(regions) == 0 || len(regions) > 32 {
		return errors.New("DERP map must contain 1 to 32 regions")
	}
	ids, codes := map[int]bool{}, map[string]bool{}
	for _, region := range regions {
		if region.ID < 900 || region.ID > 999 || !derpCodePattern.MatchString(region.Code) ||
			strings.TrimSpace(region.Name) == "" || len(region.Name) > 120 ||
			strings.ContainsAny(region.Name, "\x00\r\n") || !validDERPHost(region.Host) ||
			region.DERPPort < 1 || region.DERPPort > 65535 ||
			region.STUNPort < 1 || region.STUNPort > 65535 {
			return fmt.Errorf("invalid DERP region %d", region.ID)
		}
		if region.IPv4 != "" {
			ip, err := netip.ParseAddr(region.IPv4)
			if err != nil || !ip.Is4() {
				return errors.New("invalid DERP IPv4 address")
			}
		}
		if ids[region.ID] || codes[region.Code] {
			return errors.New("DERP region IDs and codes must be unique")
		}
		ids[region.ID], codes[region.Code] = true, true
	}
	return nil
}

func changeDERPState(state derpState, change derpChange, builtin *derpRegion, probe func(derpRegion) error) (derpState, error) {
	fail := func(msg string) (derpState, error) { return state, errors.New(msg) }
	all := append(slices.Clone(state.Active), state.Inactive...)
	find := func(id int) int { return slices.IndexFunc(all, func(r derpRegion) bool { return r.ID == id }) }
	if builtin != nil && find(builtin.ID) < 0 {
		all = append(all, *builtin)
	}
	count := len(state.Active)
	index := find(change.ID)
	if change.Action == "save" {
		if len(change.Regions) != 1 {
			return fail("请填写一条中继配置")
		}
		r := change.Regions[0]
		r.Name = strings.TrimSpace(r.Name)
		r.Host = strings.ToLower(strings.TrimSpace(r.Host))
		r.IPv4 = ""
		if r.ID == 0 {
			for id := 900; id < 999; id++ {
				code := fmt.Sprintf("relay-%d", id)
				if find(id) < 0 && !slices.ContainsFunc(all, func(x derpRegion) bool { return x.Code == code }) {
					r.ID = id
					r.Code = code
					break
				}
			}
			all = append(all, r)
		} else {
			i := find(r.ID)
			if i < count || (builtin != nil && r.ID == builtin.ID) {
				return fail("仅允许编辑已停用的外部中继")
			}
			r.Code = all[i].Code
			all[i] = r
		}
		if validateDERPRegions(all) != nil {
			return fail("请检查名称、完整域名和端口，最多保存 32 个中继")
		}
		for _, x := range all {
			if x.ID != r.ID && strings.EqualFold(x.Host, r.Host) && x.DERPPort == r.DERPPort {
				return fail("该中继地址已存在")
			}
		}
	} else {
		if index < 0 || len(change.Regions) > 0 {
			return fail("请选择列表中的中继")
		}
		r := all[index]
		switch change.Action {
		case "probe", "enable":
			if change.Action == "enable" && index < count {
				return fail("中继已启用")
			}
			if err := probe(r); err != nil {
				return state, err
			}
			if change.Action == "probe" {
				return state, nil
			}
			all[count], all[index] = all[index], all[count]
			count++
			state.EnabledAt = time.Now().Unix()
		case "disable":
			if index >= count || count <= 1 {
				return fail("至少保留一个已启用的中继")
			}
			if !change.Confirmed {
				return fail("请确认已迁移当前连接")
			}
			if wait := state.EnabledAt + 60 - time.Now().Unix(); wait > 0 {
				return fail(fmt.Sprintf("等待客户端同步配置，请在 %d 秒后重试", wait))
			}
			healthy := false
			for _, other := range all[:count] {
				if other.ID != r.ID && probe(other) == nil {
					healthy = true
					break
				}
			}
			if !healthy {
				return fail("未检测到其他可用中继，已保留当前连接配置")
			}
			count--
			all[index], all[count] = all[count], all[index]
		case "delete":
			if index < count || (builtin != nil && r.ID == builtin.ID) {
				return fail("仅允许删除已停用的外部中继")
			}
			all = slices.Delete(all, index, index+1)
		default:
			return fail("中继操作已更新，请刷新页面")
		}
	}
	state.Active = all[:count:count]
	state.Inactive = all[count:]
	state.Phase = "stable"
	state.Previous = nil
	state.Candidate = nil
	state.Evidence = ""
	state.Revision++
	return state, nil
}

func renderDERPMap(state derpState) ([]byte, error) {
	if err := validateDERPRegions(state.Active); len(state.Active) > 0 && err != nil {
		return nil, err
	}
	metadata, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	var document bytes.Buffer
	fmt.Fprintf(&document, "%s%s\nregions:\n", derpMetadataPrefix, metadata)
	if len(state.Active) == 0 {
		return []byte(fmt.Sprintf("%s%s\nregions: {}\n", derpMetadataPrefix, metadata)), nil
	}
	for _, region := range state.Active {
		fmt.Fprintf(&document, "  %d:\n    regionid: %d\n    regioncode: %s\n    regionname: %s\n    nodes:\n",
			region.ID, region.ID, strconv.Quote(region.Code), strconv.Quote(region.Name))
		fmt.Fprintf(&document, "      - name: %s\n        regionid: %d\n        hostname: %s\n        derpport: %d\n        stunport: %d\n",
			strconv.Quote(fmt.Sprint(region.ID)), region.ID, strconv.Quote(region.Host), region.DERPPort, region.STUNPort)
		if region.IPv4 != "" {
			fmt.Fprintf(&document, "        ipv4: %s\n", strconv.Quote(region.IPv4))
		}
	}
	return document.Bytes(), nil
}

func readDERPMap(path string) (derpState, error) {
	state := derpState{Enabled: true, Phase: "uninitialized"}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	defer file.Close()
	document, err := io.ReadAll(io.LimitReader(file, derpFileLimit+1))
	if err != nil {
		return state, err
	}
	line, _, _ := bytes.Cut(document, []byte("\n"))
	if len(document) > derpFileLimit || !bytes.HasPrefix(line, []byte(derpMetadataPrefix)) ||
		json.Unmarshal(line[len(derpMetadataPrefix):], &state) != nil || !state.Enabled || state.Revision == 0 {
		return derpState{}, errors.New("unmanaged or invalid DERP map")
	}
	expected, err := renderDERPMap(state)
	if err != nil || !bytes.Equal(document, expected) {
		return derpState{}, errors.New("DERP map was modified outside the management service")
	}
	return state, nil
}

func writeDERPMap(path string, state derpState) error {
	content, err := renderDERPMap(state)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".derp-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := file.Chmod(0644); err != nil {
		return err
	}
	if _, err := file.Write(content); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return publishDERPMap(file.Name(), path, state.Revision != 1)
}

func derpBuiltin() *derpRegion {
	ip := os.Getenv("HEADSCALE_DERP_BUILTIN_IPV4")
	if ip == "" {
		return nil
	}
	u, err := url.Parse(os.Getenv("HEADSCALE_URL"))
	if err != nil || u.Scheme != "https" {
		return nil
	}
	port := 443
	if u.Port() != "" {
		port, _ = strconv.Atoi(u.Port())
	}
	region := derpRegion{ID: 999, Code: "headscale", Name: "Headscale Embedded DERP", Host: u.Hostname(), IPv4: ip, DERPPort: port, STUNPort: 3478}
	if validateDERPRegions([]derpRegion{region}) != nil {
		return nil
	}
	return &region
}
func derpResponse(w http.ResponseWriter, state derpState, builtin *derpRegion, checked int) {
	jsonOut(w, struct {
		derpState
		Builtin *derpRegion `json:"builtin,omitempty"`
		Checked int         `json:"checkedId,omitempty"`
	}{state, builtin, checked})
}

func (a *app) adminHeadscaleDERP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !a.requireAdmin(w, r) {
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	path := os.Getenv("HEADSCALE_DERP_MAP_PATH")
	if path == "" && r.Method == http.MethodGet {
		jsonOut(w, derpState{Phase: "disabled"})
		return
	}
	if !filepath.IsAbs(path) {
		http.Error(w, "managed DERP map path is not configured", http.StatusServiceUnavailable)
		return
	}
	var change derpChange
	if r.Method == http.MethodPost {
		if mediaType, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); mediaType != "application/json" {
			http.Error(w, "application/json required", http.StatusUnsupportedMediaType)
			return
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&change) != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid DERP operation", http.StatusBadRequest)
			return
		}
	}
	builtin := derpBuiltin()
	derpMapMu.Lock()
	state, err := readDERPMap(path)
	derpMapMu.Unlock()
	if err != nil {
		log.Printf("DERP map read failed: %v", err)
		http.Error(w, "cannot read managed DERP map", http.StatusServiceUnavailable)
		return
	}
	if r.Method == http.MethodGet {
		derpResponse(w, state, builtin, 0)
		return
	}
	if state.Revision != change.Revision {
		http.Error(w, "配置已更新，请刷新页面", http.StatusConflict)
		return
	}
	next, err := changeDERPState(state, change, builtin, func(region derpRegion) error { return probeDERP(r.Context(), region) })
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if change.Action == "probe" {
		derpResponse(w, state, builtin, change.ID)
		return
	}
	derpMapMu.Lock()
	defer derpMapMu.Unlock()
	live, err := readDERPMap(path)
	if err != nil || live.Revision != state.Revision {
		http.Error(w, "配置已更新，请刷新页面", http.StatusConflict)
		return
	}
	if err := writeDERPMap(path, next); err != nil {
		log.Printf("DERP map write failed: %v", err)
		http.Error(w, "cannot publish managed DERP map", http.StatusServiceUnavailable)
		return
	}
	log.Printf("DERP map action=%s revision=%d actor=%q", change.Action, next.Revision, principal(r).UserID)
	derpResponse(w, next, builtin, 0)
}
