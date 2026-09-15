const fs = require('fs');
const source = fs.readFileSync('server-go/web/auth.js', 'utf8');
const admin = fs.readFileSync('server-go/web/admin.html', 'utf8');
const css = fs.readFileSync('server-go/web/admin-ui.css', 'utf8');

function makeAuth(fetch) {
  const window = {};
  // Node's BroadcastChannel keeps the event loop alive; the browser feature is
  // intentionally absent from this isolated auth-state test.
  new Function('window', 'fetch', 'URL', 'location', 'Headers', 'BroadcastChannel', source)(window, fetch, URL, { href: 'https://ops.example/admin' }, Headers, undefined);
  return window.RemoteOpsAuth;
}

(async () => {
  let auth = makeAuth(async () => ({ status: 401, ok: false }));
  let reason = '';
  auth.subscribe(state => { reason = state.reason; });
  if (await auth.restore() !== null || reason !== 'missing' || auth.token()) throw new Error('401 restore must enter the login state');

  auth = makeAuth(async () => { throw new TypeError('offline'); });
  auth.setToken({ username: 'operator', role: 'operator' });
  try { await auth.restore(); throw new Error('network restore unexpectedly succeeded'); } catch (error) {
    if (error.code !== 'auth_unavailable' || !auth.token()) throw new Error('network restore must not clear a verified session');
  }
  if (!admin.includes('authRestorePending=true') || !admin.includes('identityRestoreInFlight=true;let me;try{me=await RemoteOpsAuth.restore()}finally{identityRestoreInFlight=false}') || !admin.includes("document.body.classList.add('auth-restoring')") || !admin.includes('/auth.js?v=20260910-idle30')) throw new Error('admin restore-pending state missing');
  for (const required of ["'/api/v1/auth/activity'", "event.isTrusted", 'Date.now()-lastActivity<45000', "'pointerdown','keydown','touchstart'", "remoteOpsIdleNotice", 'async function confirmExpiry()', 'const me=await restore()']) if (!source.includes(required)) throw new Error(`idle activity control missing: ${required}`);
  if (source.includes("if(!remaining){clear('expired')")) throw new Error('an inactive tab must verify /me before declaring a shared cookie expired');
  if (source.includes("restore(){let r;try{r=await fetch('/api/v1/auth/activity'")) throw new Error('/me restore must not extend idle expiry');
  if (!css.includes('.account button{border-color:transparent') && !css.includes('.topbar .account>button{margin:0;border:1px solid #c9cde0') || !css.includes('.topbar .account>button:focus-visible')) throw new Error('account button border/focus rules missing');
  if (css.includes('.account button{border-color:transparent;background:transparent}')) throw new Error('account ghost-button override remains');
  if (!css.includes('.auth-restoring .login-card label,.auth-restoring .login-card button[type=submit]{display:none}')) throw new Error('restore state still exposes login controls');
  console.log('auth restore pending/network behavior and account button styling: PASS');
})().catch(error => { console.error(error.stack || error); process.exit(1); });
