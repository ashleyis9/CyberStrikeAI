// Run: node --test plugins/browser-extension/cyberstrikeai-browser-extension/tests/bypass.test.cjs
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

test('bypassAsk/history/clear: 路径与 body', async () => {
  const seen = [];
  const server = http.createServer(async (req, res) => {
    let body = '';
    for await (const c of req) body += c;
    seen.push({ method: req.method, url: req.url, body: body ? JSON.parse(body) : null });
    res.setHeader('Content-Type', 'application/json');
    res.end(JSON.stringify({ answer: 'A1', turns: [{ role: 'user', content: 'q' }, { role: 'assistant', content: 'A1' }] }));
  });
  await new Promise(r => server.listen(0, '127.0.0.1', r));
  try {
    const ctx = loadApi();
    const base = `http://127.0.0.1:${server.address().port}`;
    const r = await ctx.bypassAsk(base, 'tok', { channelId: 'c', conversationId: 'cv', blockContent: 'ctx', question: 'q' });
    assert.equal(r.answer, 'A1');
    assert.equal(r.turns.length, 2);
    assert.equal(seen[0].method, 'POST');
    assert.equal(seen[0].url, '/api/enhanced/bypass/ask');
    assert.equal(seen[0].body.scopeId, 'conversation');
    assert.equal(seen[0].body.blockKind, 'conversation');
    assert.equal(seen[0].body.conversationId, 'cv');
    assert.equal(seen[0].body.question, 'q');
    const t = await ctx.bypassHistory(base, 'tok', 'cv');
    assert.equal(t.length, 2);
    assert.equal(seen[1].url, '/api/enhanced/bypass/history?conversationId=cv&scopeId=conversation');
    await ctx.bypassClear(base, 'tok', 'cv');
    assert.equal(seen[2].url, '/api/enhanced/bypass/clear');
    assert.equal(seen[2].body.scopeId, 'conversation');
  } finally { await new Promise(r => server.close(r)); }
});
