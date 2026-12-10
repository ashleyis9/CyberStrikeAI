// Run: node --test plugins/browser-extension/cyberstrikeai-browser-extension/tests/trust.test.cjs
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const http = require('node:http');
const path = require('node:path');
const root = path.join(__dirname, '..');

function loadApi() {
  const ctx = vm.createContext({ fetch });
  vm.runInContext(fs.readFileSync(path.join(root, 'lib/api.js'), 'utf8'), ctx);
  return ctx;
}

test('setTrust: POST /api/enhanced/exec/trust body 带 device/action/ttl_seconds/conversation_id', async () => {
  let captured = null;
  const server = http.createServer(async (req, res) => {
    let body = '';
    for await (const c of req) body += c;
    captured = { method: req.method, url: req.url, auth: req.headers.authorization, body: JSON.parse(body || '{}') };
    res.setHeader('Content-Type', 'application/json');
    res.end(JSON.stringify({ ok: true, result: { device: 'node_home', trusted: true } }));
  });
  await new Promise(r => server.listen(0, '127.0.0.1', r));
  try {
    const ctx = loadApi();
    const base = `http://127.0.0.1:${server.address().port}`;
    const r = await ctx.setTrust(base, 'tok', 'node_home', 'on', 1800, 'conv1');
    assert.equal(captured.method, 'POST');
    assert.equal(captured.url, '/api/enhanced/exec/trust');
    assert.equal(captured.auth, 'Bearer tok');
    assert.deepEqual(JSON.parse(JSON.stringify(captured.body)),
      { device: 'node_home', action: 'on', ttl_seconds: 1800, conversation_id: 'conv1' });
    assert.equal(r.trusted, true);
    await ctx.setTrust(base, 'tok', 'node_home', 'off', 1800, '');
    assert.equal(captured.body.ttl_seconds, 0);
  } finally { await new Promise(r => server.close(r)); }
});

test('fetchExecDevices: 带出 trust 状态字段', async () => {
  const server = http.createServer((req, res) => {
    res.setHeader('Content-Type', 'application/json');
    res.end(JSON.stringify({ active: 'vps', devices: [
      { id: 'vps', kind: 'vps', online: true },
      { id: 'n1', kind: 'node', online: true, trust_eligible: true, trusted: true, trust_expires_at: 123 },
    ] }));
  });
  await new Promise(r => server.listen(0, '127.0.0.1', r));
  try {
    const ctx = loadApi();
    const { items } = await ctx.fetchExecDevices(`http://127.0.0.1:${server.address().port}`, 'tok');
    const n = items.find(i => i.id === 'n1');
    assert.equal(n.trusted, true);
    assert.equal(n.trustEligible, true);
    assert.equal(n.trustExpiresAt, 123);
  } finally { await new Promise(r => server.close(r)); }
});
