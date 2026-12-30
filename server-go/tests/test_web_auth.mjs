import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import vm from 'node:vm';

const web = new URL('../web/', import.meta.url);
const authSource = readFileSync(new URL('auth.js', web), 'utf8');

function response(status = 200, body = {}) {
  return { status, ok: status >= 200 && status < 300, text: async () => typeof body === 'string' ? body : JSON.stringify(body), json: async () => body };
}

function authHarness(handler = () => response()) {
  const requests = [];
  const context = vm.createContext({ Headers, URL, location: new URL('http://console.example.test/admin'), fetch: async (url, options = {}) => {
    const request = { url: String(url), options }; requests.push(request); return handler(request);
  }});
  context.window = context;
  vm.runInContext(authSource, context, { filename: 'auth.js' });
  return { requests, auth: context.RemoteOpsAuth };
}

test('authentication helper keeps normal operator logins in the HttpOnly cookie flow', async () => {
	const h = authHarness(); h.auth.setToken({ username: 'operator', role: 'operator' });
	assert.equal(h.auth.token(), 'cookie-session'); await h.auth.request('/api/v1/devices');
	assert.equal(h.requests.length, 1); assert.equal(h.requests[0].options.credentials, 'same-origin');
	assert.equal(h.requests[0].options.headers, undefined); assert.equal(authSource.includes('localStorage'), false);
});

test('authentication helper never exposes a bearer credential', async () => {
	const h = authHarness(); h.auth.setToken({ username: 'operator' }); await h.auth.request('/api/v1/sessions');
	assert.equal(h.requests[0].options.headers, undefined);
	assert.equal(h.requests[0].url.includes('access_token'), false); assert.equal(authSource.includes('Authorization'), false);
});

test('authentication helper rejects cross-origin targets before making a request', async () => {
	const h = authHarness(); h.auth.setToken({ username: 'operator' });
  await assert.rejects(h.auth.request('https://other.example.test/api'), /Cross-origin/); assert.equal(h.requests.length, 0);
});

test('a 401 clears the in-memory login state', async () => {
	const h = authHarness(() => response(401, 'expired')); let update;
	h.auth.subscribe(state => { update = state; }); h.auth.setToken({ username: 'operator' });
  await assert.rejects(h.auth.request('/api/v1/devices'), /登录已失效/); assert.equal(h.auth.token(), ''); assert.equal(update.reason, 'unauthorized');
});

test('logout revokes the server cookie and clears local state even if the server fails', async () => {
	const h = authHarness(() => response(503, 'temporarily unavailable')); h.auth.setToken({ username: 'operator' });
  await assert.rejects(h.auth.logout(), /temporarily unavailable/); assert.equal(h.auth.token(), '');
  assert.equal(h.requests.length, 1); assert.equal(h.requests[0].url, '/api/v1/auth/logout'); assert.equal(h.requests[0].options.credentials, 'same-origin');
});
