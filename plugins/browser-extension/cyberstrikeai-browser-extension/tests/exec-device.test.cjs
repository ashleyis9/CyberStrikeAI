// Run: node --test plugins/browser-extension/cyberstrikeai-browser-extension/tests/exec-device.test.cjs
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

test('fetchExecDevices: Auto 首位, VPS/节点含在线与出口标注', async () => {
  const server = http.createServer((req, res) => {
    assert.equal(req.url, '/api/enhanced/exec/devices');
    res.setHeader('Content-Type', 'application/json');
    res.end(JSON.stringify({
      active: 'node_home',
      devices: [
        { id: 'vps', kind: 'vps', display_name: 'VPS (大脑)', online: true },
        { id: 'node_home', kind: 'node', display_name: '家里PC', online: true, egress: 'tor' },
        { id: 'node_old', kind: 'node', display_name: '旧机', online: false },
      ],
    }));
  });
  await new Promise(r => server.listen(0, '127.0.0.1', r));
  try {
    const ctx = loadApi();
    const base = `http://127.0.0.1:${server.address().port}`;
    const { active, items } = await ctx.fetchExecDevices(base, 'tok');
    assert.equal(active, 'node_home');
    assert.equal(items[0].id, 'auto');
    assert.equal(items[1].id, 'vps');
    assert.ok(items[2].label.includes('家里PC'));
    assert.ok(items[2].label.includes('tor'));
    assert.ok(items[3].label.includes('offline'));
  } finally { await new Promise(r => server.close(r)); }
});

test('setExecDevice: PUT /api/enhanced/exec/select body 带 device', async () => {
  let captured = null;
  const server = http.createServer(async (req, res) => {
    let body = '';
    for await (const c of req) body += c;
    captured = { method: req.method, url: req.url, body: JSON.parse(body || '{}') };
    res.setHeader('Content-Type', 'application/json');
    res.end(JSON.stringify({ active: captured.body.device }));
  });
  await new Promise(r => server.listen(0, '127.0.0.1', r));
  try {
    const ctx = loadApi();
    const base = `http://127.0.0.1:${server.address().port}`;
    await ctx.setExecDevice(base, 'tok', 'node_home');
    assert.equal(captured.method, 'PUT');
    assert.equal(captured.url, '/api/enhanced/exec/select');
    assert.equal(captured.body.device, 'node_home');
  } finally { await new Promise(r => server.close(r)); }
});
