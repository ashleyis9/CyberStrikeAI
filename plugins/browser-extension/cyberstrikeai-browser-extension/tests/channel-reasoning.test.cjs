// Run: node --test plugins/browser-extension/cyberstrikeai-browser-extension/tests/channel-reasoning.test.cjs
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const http = require('node:http');
const path = require('node:path');
const root = path.join(__dirname, '..');

test('fetchAIChannels lists channels with default marker, Default entry first', async () => {
  const server = http.createServer((req, res) => {
    res.setHeader('Content-Type', 'application/json');
    res.end(JSON.stringify({
      ai: {
        default_channel: 'primary',
        channels: {
          primary: { name: 'Primary Channel', model: 'gpt-4.1' },
          backup: { name: 'Backup Channel', model: 'claude-sonnet' },
        },
      },
    }));
  });
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  try {
    const ctx = vm.createContext({ fetch });
    vm.runInContext(fs.readFileSync(path.join(root, 'lib/api.js'), 'utf8'), ctx);
    const base = `http://127.0.0.1:${server.address().port}`;
    const channels = await ctx.fetchAIChannels(base, 'test-token');
    assert.equal(channels[0].id, '');
    assert.equal(channels[0].label, 'Default');
    assert.equal(channels[1].id, 'backup');
    assert.equal(channels[1].label, 'Backup Channel');
    assert.equal(channels[2].id, 'primary');
    assert.equal(channels[2].label, 'Primary Channel (default)');
  } finally { await new Promise(resolve => server.close(resolve)); }
});

test('streamTest body includes aiChannelId and reasoning only when set', async () => {
  const requests = [];
  const server = http.createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    requests.push(JSON.parse(body));
    res.setHeader('Content-Type', 'text/event-stream');
    res.end('data: {"type":"done"}\n\n');
  });
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  try {
    const ctx = vm.createContext({ fetch, AbortController, TextDecoder });
    vm.runInContext(fs.readFileSync(path.join(root, 'lib/api.js'), 'utf8'), ctx);
    const base = `http://127.0.0.1:${server.address().port}`;

    await ctx.streamTest(base, 'test-token', { message: 'hi', agentMode: 'single' }, {});
    assert.equal('aiChannelId' in requests[0], false);
    assert.equal('reasoning' in requests[0], false);

    await ctx.streamTest(base, 'test-token', {
      message: 'hi', agentMode: 'single', aiChannelId: 'backup', thinkingMode: 'on', thinkingEffort: 'high',
    }, {});
    assert.equal(requests[1].aiChannelId, 'backup');
    assert.deepEqual(requests[1].reasoning, { mode: 'on', effort: 'high' });

    await ctx.streamTest(base, 'test-token', {
      message: 'hi', agentMode: 'single', thinkingEffort: 'ultra',
    }, {});
    assert.deepEqual(requests[2].reasoning, { mode: '', effort: 'ultra' });
  } finally { await new Promise(resolve => server.close(resolve)); }
});

test('storage persists and loads channel/thinking selections', async () => {
  const local = {}, session = {};
  const store = data => ({ get: (_, cb) => cb({ ...data }), set: (obj, cb) => { Object.assign(data, obj); cb(); } });
  const ctx = vm.createContext({
    CSAI_DEFAULT_INSTRUCTION: '', SESSION_TOKEN_EXPIRY_KEY: 'expiry',
    chrome: { runtime: { id: 'test' }, storage: { local: store(local), session: store(session) } },
  });
  vm.runInContext(fs.readFileSync(path.join(root, 'lib/storage.js'), 'utf8'), ctx);
  const before = await ctx.loadConfig();
  assert.equal(before.lastChannelId, '');
  assert.equal(before.lastThinkingMode, '');
  assert.equal(before.lastThinkingEffort, '');
  await ctx.saveConfig({ lastChannelId: 'backup', lastThinkingMode: 'on', lastThinkingEffort: 'high' });
  const after = await ctx.loadConfig();
  assert.equal(after.lastChannelId, 'backup');
  assert.equal(after.lastThinkingMode, 'on');
  assert.equal(after.lastThinkingEffort, 'high');
});
