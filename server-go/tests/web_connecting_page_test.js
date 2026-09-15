const fs = require('fs');
const html = fs.readFileSync('server-go/web/admin.html', 'utf8');
const start = html.indexOf('function renderWebConnectionPage(');
const end = html.indexOf('function openWebWindow()', start);
if (start < 0 || end < 0) throw new Error('web connection page renderer missing');
const renderWebConnectionPage = new Function(`${html.slice(start, end)};return renderWebConnectionPage`)();

function pageHarness() {
  const title = { textContent: '' }, status = { textContent: '' }, classes = new Set();
  const document = {
    output: '', open() {}, write(value) { this.output += value; }, close() {},
    getElementById(id) { return id === 'webConnectionTitle' ? title : status; },
    querySelector() { return { classList: { add(value) { classes.add(value); } } }; },
  };
  return { page: { document }, document, title, status, classes };
}
let test = pageHarness();
renderWebConnectionPage(test.page, '正在通过网关连接设备 Web 服务…');
if (!test.document.output.includes('connection-card') || !test.document.output.includes('prefers-reduced-motion:reduce') || !test.document.output.includes('connection-spin') || test.title.textContent !== '连接设备' || test.status.textContent !== '正在通过网关连接设备 Web 服务…' || test.classes.size) throw new Error('normal connection card render failed');
test = pageHarness();
const unsafe = '<img src=x onerror=alert(1)>';
renderWebConnectionPage(test.page, unsafe, true);
if (test.title.textContent !== '无法连接设备' || test.status.textContent !== unsafe || !test.classes.has('connection-error') || test.document.output.includes(unsafe)) throw new Error('error connection card did not keep error text safe');
if (!html.includes('renderWebConnectionPage(page,String(e?.message||\'无法建立设备连接\'),true)')) throw new Error('web launch error does not reuse connection card');
console.log('web connection waiting/error card rendering: PASS');
