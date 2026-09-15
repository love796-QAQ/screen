const fs = require('fs');
const assert = require('assert');

const admin = fs.readFileSync('server-go/web/admin.html', 'utf8');
const css = fs.readFileSync('server-go/web/admin-ui.css', 'utf8');
const selectUI = fs.readFileSync('server-go/web/select-ui.js', 'utf8');
const dialogStart = admin.indexOf('<dialog id="temporaryAccessDialog"');
const dialogEnd = admin.indexOf('</dialog>', dialogStart) + '</dialog>'.length;
const dialog = admin.slice(dialogStart, dialogEnd);

assert(dialogStart >= 0 && dialogEnd > dialogStart, 'temporary access dialog exists');
assert(dialog.includes('class="modal-shell"'), 'temporary dialog uses shared modal shell');
assert(dialog.includes('class="modal-form" onsubmit="saveTemporaryAccess(event)"'), 'temporary form keeps one submit handler');
assert(dialog.includes('<header class="modal-head">'), 'temporary header is fixed shell content');
assert(dialog.includes('class="modal-body temporary-access-body"'), 'temporary fields have dedicated scroll body');
assert(dialog.indexOf('class="form-actions"') > dialog.indexOf('temporary-access-body'), 'actions follow scroll body');
assert.strictEqual((dialog.match(/type="submit"/g) || []).length, 1, 'temporary form has one submit button');
for (const id of ['temporaryHost', 'temporaryType', 'temporaryTypeButtons', 'temporaryPort', 'temporaryProtocol', 'temporaryCredentialMode', 'temporaryIdentity', 'temporaryAccessMessage', 'temporaryAccessSave']) {
  assert(dialog.includes(`id="${id}"`), `keeps ${id}`);
}
assert(css.includes('dialog.modal-shell{max-height:calc(100dvh - 32px)'), 'shell respects dynamic viewport');
assert(css.includes('.modal-shell>.modal-form{display:flex;min-height:0'), 'form can shrink around scroll body');
assert(css.includes('.modal-shell .modal-body{min-height:0;overflow:auto'), 'body owns scrolling');
assert(css.includes('overscroll-behavior:contain'), 'body scroll does not chain to page');
assert(css.includes('env(safe-area-inset-bottom)'), 'actions respect iPad safe area');
assert(/window\.addEventListener\("scroll",\s*reposition,\s*true\)/.test(selectUI), 'select list repositions on nested body scroll');

console.log('temporary modal shell assertions passed');
