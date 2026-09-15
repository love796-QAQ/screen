const fs = require('fs');
const html = fs.readFileSync('server-go/web/admin.html', 'utf8');
const css = fs.readFileSync('server-go/web/admin-ui.css', 'utf8');

function between(first, next) {
  const start = html.indexOf(first), end = html.indexOf(next, start);
  if (start < 0 || end < 0) throw new Error(`missing ${first}`);
  return html.slice(start, end);
}
const syncCode = between('function syncTypeSegment', 'function switchDeviceSettingsType');
const diagnosticCode = between('function setDiagnosticType', 'function networkDiagnostic');
const nodes = {};
function node(extra = {}) {
  return Object.assign({ value: '', hidden: false, disabled: false, required: false, attributes: {}, setAttribute(k, v) { this.attributes[k] = String(v); } }, extra);
}
function segment(types) {
  const result = node({ buttons: [] });
  const setButtons = values => { result.buttons = values.map(type => node({ dataset: { type }, disabled: false, classList: { values: new Set(), toggle(name, on) { on ? this.values.add(name) : this.values.delete(name); } } })); };
  setButtons(types);
  Object.defineProperty(result, 'innerHTML', { set(markup) { setButtons([...markup.matchAll(/data-type="([^"]+)"/g)].map(match => match[1])); } });
  result.querySelectorAll = () => result.buttons;
  result.querySelector = selector => result.buttons.find(button => selector.includes(button.dataset.type));
  return result;
}
nodes.diagnosticType = node({ value: 'tcp' });
nodes.diagnosticPortField = node();
nodes.diagnosticPort = node({ value: '80', required: true });
nodes.diagnosticTypeButtons = segment(['tcp', 'icmp']);
const $ = id => nodes[id];
const api = new Function('$', `${syncCode}\n${diagnosticCode}\nreturn {syncTypeSegment,setDiagnosticType,updateDiagnosticType}`)($);

api.updateDiagnosticType();
if (nodes.diagnosticPortField.hidden || nodes.diagnosticPort.disabled || !nodes.diagnosticPort.required || !nodes.diagnosticTypeButtons.buttons[0].classList.values.has('active') || nodes.diagnosticTypeButtons.buttons[0].attributes['aria-pressed'] !== 'true') throw new Error('TCP initial state regression');
api.setDiagnosticType('icmp');
if (!nodes.diagnosticPortField.hidden || !nodes.diagnosticPort.disabled || nodes.diagnosticPort.required || !nodes.diagnosticTypeButtons.buttons[1].classList.values.has('active') || nodes.diagnosticTypeButtons.buttons[0].attributes['aria-pressed'] !== 'false') throw new Error('ICMP field state regression');
// Blur must not affect persistent class/ARIA state; focus is intentionally not part of the mock.
api.syncTypeSegment(nodes.diagnosticTypeButtons, 'icmp');
if (!nodes.diagnosticTypeButtons.buttons[1].classList.values.has('active') || nodes.diagnosticTypeButtons.buttons[1].attributes['aria-pressed'] !== 'true') throw new Error('selected state is focus-dependent');
nodes.temporaryTypeButtons = segment(['web', 'ssh', 'sftp']);
for (const type of ['web', 'ssh', 'sftp']) { api.syncTypeSegment(nodes.temporaryTypeButtons, type); const selected = nodes.temporaryTypeButtons.buttons.find(button => button.dataset.type === type); if (!selected.classList.values.has('active') || selected.attributes['aria-pressed'] !== 'true') throw new Error(`temporary ${type} selection did not persist after blur`); }
nodes.deviceSettingsType = node({ value: 'ssh' }); nodes.deviceSettingsTypeField = node(); nodes.deviceSettingsTypeButtons = segment([]); nodes.deviceWebFields = node(); nodes.deviceSSHFields = node(); nodes.sshPort = node(); nodes.settingsNewIdentity = node(); nodes.sshSettingsError = node();
const deviceCode = between('function syncTypeSegment', 'async function openDeviceSettings');
const deviceAPI = new Function('$', `${deviceCode}\nreturn {renderDeviceSettingsTypes,setDeviceSettingsType}`)($);
deviceAPI.renderDeviceSettingsTypes(true, false);
if (nodes.deviceSettingsType.value !== 'web' || nodes.deviceSettingsTypeButtons.buttons.length !== 1 || !nodes.deviceSettingsTypeButtons.buttons[0].classList.values.has('active')) throw new Error('web-only device segment regression');
deviceAPI.renderDeviceSettingsTypes(false, true);
if (nodes.deviceSettingsType.value !== 'ssh' || nodes.deviceSettingsTypeButtons.buttons.length !== 1 || nodes.deviceSettingsTypeButtons.buttons[0].attributes['aria-pressed'] !== 'true') throw new Error('ssh-only device segment regression');
deviceAPI.renderDeviceSettingsTypes(true, true); deviceAPI.setDeviceSettingsType('web');
if (nodes.deviceSettingsType.value !== 'web' || !nodes.deviceSettingsTypeButtons.buttons.find(button => button.dataset.type === 'web').classList.values.has('active')) throw new Error('dual-service device segment switch regression');
for (const id of ['temporaryTypeButtons', 'deviceSettingsTypeButtons', 'diagnosticTypeButtons']) if (!html.includes(`id="${id}" class="type-segment"`)) throw new Error(`missing segmented ${id}`);
if (!html.includes("type==='sftp'?'ssh':type") || !html.includes('if(type===\'tcp\')body.port=port')) throw new Error('existing request mappings changed');
if (!css.includes('.type-segment button.active,.type-segment button[aria-pressed="true"]') || !css.includes('background:#ececff!important') || !css.includes('color:#3f40aa!important')) throw new Error('persistent selected CSS missing');
if (!/\/admin-ui\.css\?v=[^"']+/.test(html)) throw new Error('admin UI stylesheet must retain a versioned cache key');
if ((html.match(/data-type="(?:web|ssh|sftp|tcp|icmp)"/g) || []).length < 5 || !html.includes("choices.map(([value,label])=>'<button type=\"button\" data-type=\"'+value+'\"")) throw new Error('segment buttons missing');
console.log('type segmented controls: TCP/ICMP state, persistent selection, and existing mappings: PASS');
