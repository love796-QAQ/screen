const assert = require("assert");
const fs = require("fs");
const vm = require("vm");
const path = require("path");

(async () => {

const html = fs.readFileSync(path.join(__dirname, "..", "web", "sftp.html"), "utf8");
// The page contract is deliberately read from the actual HTML, not a hand-made
// list of controls.  This catches a layout refactor that removes a required ID.
const domIds = [...html.matchAll(/\bid="([^"]+)"/g)].map(match => match[1]);
for (const required of ["file", "mkdir", "path", "parent", "load", "rows", "selectionCount", "batchDownload", "batchRemove", "selectAll"]) {
  assert(domIds.includes(required), `static workspace is missing #${required}`);
}
assert(/class="workspace-top"[\s\S]*id="file"[\s\S]*id="mkdir"[\s\S]*class="selection-tools" hidden/.test(html), "top workspace controls must be static HTML");
assert(/class="path-row workspace-path"[\s\S]*id="path"[\s\S]*id="parent"[\s\S]*id="load"/.test(html), "path row must be static HTML");
assert(!html.includes("old.remove()") && !html.includes("head.replaceWith(top)"), "workspace must not be rebuilt at runtime");
assert(!html.includes('id="clearSelection"') && !html.includes("目录内容") && !html.includes("通过受控网关访问"), "workspace must not retain removed controls or heading");
assert(!html.includes('id="up"') && !html.includes("uploadPending"), "only the file picker may initiate uploads");
const markerMatch = html.match(/<script>\s*(?=const id=new URLSearchParams\(location.search\))/);
const marker = markerMatch && markerMatch[0];
const start = marker ? html.indexOf(marker) + marker.length : -1;
const end = html.indexOf("</script>", start);
assert(start >= 0 && end > start, "SFTP page script missing");
let source = html.slice(start, end);
const bootstrap = "let uploadPath=null";
source = source.replace(bootstrap, `
globalThis.__sftpTest={
 seed(path,items){loadedPath=path;entries=items;selected=new Map();busy=false;updateSelectionControls()},
 state(){return {busy,loadedPath,selected:[...selected.keys()],generation:loadGeneration}},
 fullPath,clearSelection,load,removeEntries,updateSelectionControls,render
};
${bootstrap}`);
source = source.replace("if(!items.length||!await confirmRemoval(items))return;", "if(!items.length)return;");

function element() {
  return {
    disabled: false, checked: false, indeterminate: false, files: [], value: "", textContent: "", className: "", innerHTML: "", classList:{toggle(){}},
    children: [], appendChild(child) { this.children.push(child); }, append(...children) { this.children.push(...children); }, setAttribute() {}, querySelectorAll() { return []; }, querySelector() { return { focus() {} }; }, focus() {}, select() {}, showModal() {},
  };
}
const ids = Object.fromEntries(domIds.map(x => [x, element()]));
ids.selectionCount.parentElement = element();
ids.path.value = "/tmp";
const calls = [], pendingLists = [];
let authToken = null, authListener;
const auth = {
  token: () => authToken,
  requireToken() {},
  subscribe(listener) { authListener = listener; },
  async restore() { authToken = "token"; authListener({ token: authToken, reason: "login" }); return { username: "test" }; },
  async request(path, options) {
    calls.push({ type: "request", path, options });
    if (path.endsWith("/sftp/upload") && options.body.get("path").includes("bad")) throw Error("upload failed");
    return { blob: async () => new Blob(["x"]) };
  },
  async json(path, options) {
    calls.push({ type: "json", path, options });
    if (path.endsWith("/attach")) return {attachmentId:"test-attachment"};
    if (path.endsWith("/sftp/remove")) {
      const target = JSON.parse(options.body).path;
      if (target.endsWith("/bad")) throw Error("remove failed");
      return {};
    }
    if (path.endsWith("/sftp/list")) {
      if (pendingLists.length) return pendingLists.shift();
      return { entries: [{ name: "good", isDir: false }, { name: "bad", isDir: false }] };
    }
    return {};
  },
};
class FormDataMock { constructor() { this.values = new Map(); } append(k, v) { this.values.set(k, v); } get(k) { return this.values.get(k); } }
const context = {
  URLSearchParams, FormData: FormDataMock, Blob, setTimeout, clearTimeout,
  location: { search: "?session=test" }, window: { addEventListener() {}, close() {} },
  document: { addEventListener() {}, getElementById: x => ids[x], createElement: () => element() },
  RemoteOpsAuth: auth, RemoteOpsTime: { format: x => String(x || "") }, RemoteOpsHostTrust: { async gate() { return { ok: true }; }, message(error) { return error.message; } }, console,
};
context.addEventListener = context.window.addEventListener;
context.window = context.globalThis = context;
context.navigator = {onLine:true};
const script = file => fs.readFileSync(path.join(__dirname, "..", "web", file), "utf8");
vm.runInNewContext(script("session-retry.js"), context);
vm.runInNewContext(source, context);
vm.runInNewContext(script("sftp-session.js"), context);
const t = context.__sftpTest;

// Exercise the real page bootstrap: restore emits login, which must not clear
// the page while restoring; it then performs the first directory list.
await new Promise(resolve => setImmediate(resolve));
assert(calls.some(x => x.type === "json" && x.path.endsWith("/sftp/list")), "restore must trigger directory load");
assert.strictEqual(ids.msg.className, "status success");
assert(!ids.msg.textContent.includes("登录状态已更改"));
assert.strictEqual(t.state().loadedPath, "/tmp");

// Enter in the real path input loads the typed path; IME composition does not.
let prevented = false;
const listCalls = () => calls.filter(x => x.type === "json" && x.path.endsWith("/sftp/list")).length;
const beforeIme = listCalls();
ids.path.value = "/ime"; ids.path.onkeydown({ key: "Enter", isComposing: true, preventDefault() { prevented = true; } });
assert.strictEqual(listCalls(), beforeIme); assert.strictEqual(prevented, false);
ids.path.value = "/entered"; ids.path.onkeydown({ key: "Enter", isComposing: false, preventDefault() { prevented = true; } });
await new Promise(resolve => setImmediate(resolve));
assert.strictEqual(prevented, true); assert.strictEqual(t.state().loadedPath, "/entered");
ids.path.value = "/tmp";

// Current-list all/select-indeterminate/clear state.
t.seed("/tmp", [{ name: "good", isDir: false }, { name: "bad", isDir: false }]);
ids.selectAll.checked = true; ids.selectAll.onchange();
assert.deepStrictEqual(Array.from(t.state().selected).sort(), ["/tmp/bad", "/tmp/good"]);
assert.strictEqual(ids.selectAll.indeterminate, false);
t.clearSelection();
assert.strictEqual(ids.selectionCount.textContent, "选中 0 项");
assert.strictEqual(ids.selectAll.checked, false);
t.seed("/tmp", [{ name: "visible.txt", isDir: false }]);
t.render?.();
assert.strictEqual(ids.rows.children.at(-1).children[1].children.at(-1).textContent, "visible.txt", "rendered name text stays in the name td");

// The refresh click passes an event, while load still receives an empty Set.
await ids.load.onclick({ type: "click" });
assert.strictEqual(t.state().loadedPath, "/tmp");

// The tested function uses captured full paths, not a later path field value.
t.seed("/tmp", [{ name: "good", isDir: false }, { name: "bad", isDir: false }]);
await t.removeEntries([{ path: "/tmp/good", name: "good" }, { path: "/tmp/bad", name: "bad" }]);
const removed = calls.filter(x => x.path.endsWith("/sftp/remove")).map(x => JSON.parse(x.options.body).path);
assert.deepStrictEqual(removed, ["/tmp/good", "/tmp/bad"]);
assert.deepStrictEqual(Array.from(t.state().selected), ["/tmp/bad"]);

// Choosing files uploads immediately to the path captured before the picker
// opens, even if the visible path changes while it is open.
t.seed("/tmp", [{ name: "good", isDir: false }]);
ids.file.files = [{ name: "one.txt" }, { name: "two.txt" }];
ids.file.onclick(); ids.path.value = "/changed";
await ids.file.onchange();
assert.deepStrictEqual(calls.filter(x => x.type === "request" && x.path.endsWith("/sftp/upload")).map(x => x.options.body.get("path")), ["/tmp/one.txt", "/tmp/two.txt"]);
assert.strictEqual(ids.file.value, "", "upload clears input so the same file can be selected again");

// Cancelling the native picker produces an empty change and no request.
const uploadCount = calls.filter(x => x.type === "request" && x.path.endsWith("/sftp/upload")).length;
ids.file.onclick(); ids.file.files = []; await ids.file.onchange();
assert.strictEqual(calls.filter(x => x.type === "request" && x.path.endsWith("/sftp/upload")).length, uploadCount);

// A stale list response cannot overwrite a newer directory load.
let firstResolve, secondResolve;
pendingLists.push(new Promise(resolve => { firstResolve = resolve; }), new Promise(resolve => { secondResolve = resolve; }));
ids.path.value = "/old"; const first = t.load(); ids.path.value = "/new"; const second = t.load();
secondResolve({ entries: [{ name: "new-file", isDir: false }] }); await second;
firstResolve({ entries: [{ name: "old-file", isDir: false }] }); await first;
assert.strictEqual(t.state().loadedPath, "/new");
assert.strictEqual(t.state().busy, false);

// A genuine session loss is the opposite of restore: clear sensitive pending
// state, empty rows, disable controls, and keep the visible error message.
ids.file.files = [{ name: "pending.txt" }];
authToken = null;
authListener({ token: null, reason: "logout", message: "登录状态已更改" });
assert.strictEqual(ids.file.value, "");
assert.strictEqual(ids.rows.innerHTML, "");
assert.strictEqual(ids.load.disabled, true);
assert.strictEqual(ids.msg.className, "status error");
assert.strictEqual(ids.msg.textContent, "登录状态已更改");
console.log("sftp logic mock OK");
})().catch(error => { console.error(error); process.exitCode = 1; });
