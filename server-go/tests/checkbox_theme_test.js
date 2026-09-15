const fs = require('fs');

const admin = fs.readFileSync('server-go/web/admin.html', 'utf8');
const adminCSS = fs.readFileSync('server-go/web/admin-ui.css', 'utf8');
const sftp = fs.readFileSync('server-go/web/sftp.html', 'utf8');

if (!/\/admin-ui\.css\?v=[^"']+/.test(admin)) throw new Error('admin checkbox stylesheet must use a versioned cache key');
for (const selector of [
  'input[type=checkbox]:not(#fixedDeviceWebEnabled):not(#fixedDeviceSSHEnabled):not(#deviceWebEnabled):not(#deviceSSHEnabled)',
  'accent-color:#625ee8',
  ':checked,input[type=checkbox]:not(#fixedDeviceWebEnabled):not(#fixedDeviceSSHEnabled):not(#deviceWebEnabled):not(#deviceSSHEnabled):indeterminate{accent-color:#625ee8}',
  ':focus-visible{outline:0;box-shadow:0 0 0 3px rgba(98,94,232,.22)',
  ':disabled{cursor:not-allowed;opacity:.55}'
]) if (!adminCSS.includes(selector)) throw new Error(`admin checkbox state rule missing: ${selector}`);

if (!adminCSS.includes('.modal-shell #fixedDeviceWebEnabled,.modal-shell #fixedDeviceSSHEnabled{appearance:none')) throw new Error('fixed device controls no longer retain switch treatment');
if (!adminCSS.includes('input[type=checkbox]:not(#fixedDeviceWebEnabled):not(#fixedDeviceSSHEnabled):not(#deviceWebEnabled):not(#deviceSSHEnabled){accent-color:#625ee8')) throw new Error('native checkbox rule would include device service switches');

for (const required of ['id="selectAll"', '.select-cell input,.select-all{-webkit-appearance:auto;appearance:auto;accent-color:#625ee8', '.select-cell input:indeterminate,.select-all:indeterminate', '.select-cell input:disabled,.select-all:disabled']) {
  if (!sftp.includes(required)) throw new Error(`sftp checkbox state rule missing: ${required}`);
}
if (sftp.includes('/admin-ui.css')) throw new Error('sftp must keep its own platform page checkbox rules rather than depend on admin UI');
if (!sftp.includes("$('selectAll').indeterminate=")) throw new Error('sftp indeterminate selection state regressed');
if (!adminCSS.includes('#fixedDeviceDialog .check-line{min-height:44px;gap:12px;margin:12px 0 7px;padding:10px 12px')) throw new Error('fixed-device switch rows need explicit touch spacing');
if (!sftp.includes('.select-cell input:focus,.select-all:focus{border-color:initial;box-shadow:none}.select-cell input:focus-visible,.select-all:focus-visible{outline:0;box-shadow:0 0 0 3px')) throw new Error('sftp checkbox focus treatment must not persist after mouse focus');

console.log('checkbox theme tests passed');
