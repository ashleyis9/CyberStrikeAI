const AGENT_MODES = [
  { id: 'single', label: 'Pi Single', path: '/api/eino-agent/stream' },
  { id: 'deep', label: 'Deep (DeepAgent)', path: '/api/multi-agent/stream', orchestration: 'deep' },
  { id: 'plan_execute', label: 'Plan-Execute', path: '/api/multi-agent/stream', orchestration: 'plan_execute' },
  { id: 'supervisor', label: 'Supervisor', path: '/api/multi-agent/stream', orchestration: 'supervisor' },
];

function agentModeById(id) {
  return AGENT_MODES.find((m) => m.id === id) || AGENT_MODES[0];
}

async function apiFetch(baseUrl, path, options = {}) {
  let res;
  try {
    res = await fetch(baseUrl + path, options);
  } catch (err) {
    if (err && err.name === 'AbortError') throw err;
    const detail = err instanceof Error ? err.message : String(err);
    const e = new Error(
      `Cannot reach ${baseUrl}. Check network/CORS and trust the HTTPS certificate in this browser` +
      (detail ? ` (${detail})` : '')
    );
    e.network = true;
    e.cause = err;
    throw e;
  }
  const text = await res.text();
  let json = null;
  try {
    json = text ? JSON.parse(text) : null;
  } catch (_) {
    json = null;
  }
  if (!res.ok) {
    const err = new Error((json && json.error) || text || `HTTP ${res.status}`);
    err.status = res.status;
    throw err;
  }
  return json;
}

async function loginAndValidate(baseUrl, username, password, signal) {
  username = username.trim();
  if (!username || [...username].length > 64) {
    throw new Error('Username is required and must not exceed 64 characters');
  }
  const login = await apiFetch(baseUrl, '/api/auth/login', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
    body: JSON.stringify({ username, password }),
    signal,
  });
  const token = login && login.token;
  if (!token) throw new Error('Login response missing token');
  await validateTokenSession(baseUrl, token, signal);
  return {
    token,
    expiresAt: (login && login.expires_at) || '',
  };
}

async function validateTokenSession(baseUrl, token, signal) {
  await apiFetch(baseUrl, '/api/auth/validate', {
    method: 'GET',
    headers: { Authorization: `Bearer ${token}` },
    signal,
  });
}

async function fetchProjects(baseUrl, token, signal) {
  const data = await apiFetch(baseUrl, '/api/projects?limit=500', {
    headers: { Authorization: `Bearer ${token}` },
    signal,
  });
  const list = (data && data.projects) || [];
  const out = [{ id: '', label: '(none)' }];
  for (const p of list) {
    if (!p.id) continue;
    let label = p.name || p.id;
    if (p.status === 'archived') label += ' [archived]';
    out.push({ id: p.id, label });
  }
  return out;
}

async function fetchRoles(baseUrl, token, signal) {
  const data = await apiFetch(baseUrl, '/api/roles', {
    headers: { Authorization: `Bearer ${token}` },
    signal,
  });
  const list = (data && data.roles) || [];
  const out = [];
  for (const r of list) {
    if (r.enabled === false) continue;
    if (!r.name) continue;
    // Server default role is named "默认"; map to empty id + English label (UI is EN).
    // Skip it here and prepend a single Default entry below — avoids Default + 默认.
    if (r.name === '默认') continue;
    out.push({ id: r.name, label: r.name });
  }
  out.sort((a, b) => a.label.localeCompare(b.label, undefined, { sensitivity: 'base' }));
  out.unshift({ id: '', label: 'Default' });
  return out;
}

async function fetchAIChannels(baseUrl, token, signal) {
  const data = await apiFetch(baseUrl, '/api/config', {
    headers: { Authorization: `Bearer ${token}` },
    signal,
  });
  const ai = (data && data.ai) || {};
  const channels = ai.channels || {};
  const defaultChannel = ai.default_channel || '';
  const out = [{ id: '', label: 'Default' }];
  const ids = Object.keys(channels).sort((a, b) => a.localeCompare(b, undefined, { sensitivity: 'base' }));
  for (const id of ids) {
    const ch = channels[id] || {};
    let label = ch.name || ch.model || id;
    if (id === defaultChannel) label += ' (default)';
    out.push({ id, label });
  }
  return out;
}

async function fetchExecDevices(baseUrl, token, signal) {
  const data = await apiFetch(baseUrl, '/api/enhanced/exec/devices', {
    headers: { Authorization: `Bearer ${token}` },
    signal,
  });
  const active = (data && data.active) || 'auto';
  const list = (data && data.devices) || [];
  const items = [{ id: 'auto', label: 'Auto (prefer node, else VPS)' }];
  for (const d of list) {
    let label = d.display_name || d.id;
    if (d.id !== 'vps' && !d.online) label += ' · offline';
    if (d.egress) label += ' · ' + d.egress;
    const tw = d.trust && typeof d.trust === 'object' ? d.trust : null;
    items.push({
      id: d.id,
      label,
      kind: d.kind || '',
      online: d.kind === 'vps' ? true : !!d.online,
      trustEligible: !!(d.trust_eligible || (tw && tw.eligible)),
      trusted: !!(d.trusted || (tw && tw.trusted)),
      trustExpiresAt: Number(d.trust_expires_at || (tw && tw.expires_at) || 0),
      trustActor: d.trust_actor || (tw && tw.actor) || '',
    });
  }
  return { active, items };
}

async function setExecDevice(baseUrl, token, device, signal) {
  await apiFetch(baseUrl, '/api/enhanced/exec/select', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` },
    body: JSON.stringify({ device: device || 'auto' }),
    signal,
  });
}

// 危险 HITL 操作: 逐节点 trust(全权限)开关。调用方必须先做二次确认。
// action: 'on' | 'off'; ttlSeconds: 0=不自动回落。
async function setTrust(baseUrl, token, device, action, ttlSeconds, conversationId, signal) {
  const data = await apiFetch(baseUrl, '/api/enhanced/exec/trust', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` },
    body: JSON.stringify({
      device,
      action,
      ttl_seconds: action === 'on' ? Math.max(0, Number(ttlSeconds) || 0) : 0,
      conversation_id: conversationId || '',
    }),
    signal,
  });
  return (data && data.result) || data || {};
}

// 旁路追问(整段对话): blockKind/scopeId 固定 conversation。
async function bypassAsk(baseUrl, token, params, signal) {
  const p = params || {};
  const data = await apiFetch(baseUrl, '/api/enhanced/bypass/ask', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` },
    body: JSON.stringify({
      channelId: p.channelId || '',
      conversationId: p.conversationId || '',
      scopeId: 'conversation',
      blockKind: 'conversation',
      blockLabel: p.blockLabel || '整段对话',
      blockContent: p.blockContent || '',
      question: p.question || '',
      history: Array.isArray(p.history) ? p.history : [],
    }),
    signal,
  });
  return { answer: (data && data.answer) || '', turns: (data && data.turns) || [] };
}

async function bypassHistory(baseUrl, token, conversationId, signal) {
  const q = `conversationId=${encodeURIComponent(conversationId)}&scopeId=conversation`;
  const data = await apiFetch(baseUrl, '/api/enhanced/bypass/history?' + q, {
    headers: { Authorization: `Bearer ${token}` },
    signal,
  });
  return (data && data.turns) || [];
}

async function bypassClear(baseUrl, token, conversationId, signal) {
  await apiFetch(baseUrl, '/api/enhanced/bypass/clear', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` },
    body: JSON.stringify({ conversationId, scopeId: 'conversation' }),
    signal,
  });
}

function extractConversationId(ev) {
  if (!ev || typeof ev !== 'object') return '';
  if (ev.conversationId) return String(ev.conversationId).trim();
  if (ev.data && ev.data.conversationId) return String(ev.data.conversationId).trim();
  return '';
}

async function streamTest(baseUrl, token, options, handlers) {
  const mode = agentModeById(options.agentMode);
  const body = {
    message: options.message,
    conversationId: '',
    role: options.role || '',
  };
  if (options.projectId) body.projectId = options.projectId;
  if (mode.orchestration) body.orchestration = mode.orchestration;
  if (options.aiChannelId) body.aiChannelId = options.aiChannelId;
  if (options.thinkingMode || options.thinkingEffort) {
    body.reasoning = {
      mode: options.thinkingMode || '',
      effort: options.thinkingEffort || '',
    };
  }

  const controller = new AbortController();
  if (handlers.setAbortController) handlers.setAbortController(controller);

  const res = await fetch(baseUrl + mode.path, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Accept: 'text/event-stream',
      Authorization: `Bearer ${token}`,
    },
    body: JSON.stringify(body),
    signal: controller.signal,
  });

  if (!res.ok) {
    const t = await res.text();
    const err = new Error(t || `HTTP ${res.status}`);
    err.status = res.status;
    throw err;
  }

  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';

  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    const lines = buffer.split('\n');
    buffer = lines.pop() || '';
    for (const line of lines) {
      if (!line.startsWith('data:')) continue;
      const json = line.slice(5).trim();
      if (!json) continue;
      let ev;
      try {
        ev = JSON.parse(json);
      } catch (_) {
        continue;
      }
      const type = ev.type || '';
      const message = ev.message || '';
      if (handlers.onEvent) handlers.onEvent(type, message, ev);
      if (type === 'done') {
        if (handlers.onDone) handlers.onDone();
        return;
      }
    }
  }
  if (handlers.onDone) handlers.onDone();
}

async function cancelByConversationId(baseUrl, token, conversationId) {
  await apiFetch(baseUrl, '/api/agent-loop/cancel', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${token}`,
    },
    body: JSON.stringify({ conversationId }),
  });
}
