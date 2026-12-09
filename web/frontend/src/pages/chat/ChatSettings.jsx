import { useEffect, useId, useRef, useState } from 'react';
import { Button, Dropdown, Input, RadioGroup, Select, SideSheet, Slider, Spin, TextArea, Typography } from '@douyinfe/semi-ui';
import { IconBolt, IconChevronRight, IconUndo } from '@douyinfe/semi-icons';
import { useResource } from '../../components/hooks';
import { ErrorBanner, toastError, toastSuccess, toastWarning } from '../../components/ui';
import { api } from '../../lib/http';
import { useAuth } from '../../lib/auth';
import { useT } from '../../lib/i18n';
import { modelChannelName, modelChannelOptions, selectedModelChannelName } from '../../lib/model-channel';
import { REASONING_EFFORTS, REASONING_MODES, reasoningSummary } from './useModelPreferences';

const { Text } = Typography;
const HITL_MODES = ['off', 'approval', 'review_edit'];
const HITL_TIMEOUTS = [60, 300, 600, 0];
const DEFAULT_HITL_SESSION_TOOL_WHITELIST = 'tool_search, skill, task, write_todos, transfer_to_agent, exit, TaskCreate, TaskGet, TaskUpdate, TaskList, upsert_project_fact, get_project_fact';

function normalizeMode(mode, enabled) {
    if (enabled === false) return 'off';
    return HITL_MODES.includes(mode) ? mode : 'off';
}

function normalizeReviewer(reviewer) {
    return reviewer === 'audit_agent' ? 'audit_agent' : 'human';
}

function normalizeTimeout(value, fallback = 300) {
    if (value === undefined || value === null || value === '') return fallback;
    const parsed = Number(value);
    if (!Number.isFinite(parsed)) return fallback;
    return Math.max(0, Math.min(86400, Math.round(parsed)));
}

function splitTools(value) {
    const tools = Array.isArray(value) ? value : String(value || '').split(/[,\n\r]+/);
    return tools.map(tool => String(tool || '').trim()).filter(Boolean);
}

function sessionToolsForDisplay(value, globalTools) {
    const global = new Set(splitTools(globalTools).map(tool => tool.toLowerCase()));
    return splitTools(value).filter(tool => !global.has(tool.toLowerCase())).join(', ');
}

function formFromConfig(data, conversationId, draft) {
    if (draft) {
        return {
            mode: normalizeMode(draft.mode, draft.enabled),
            reviewer: normalizeReviewer(draft.reviewer),
            timeoutSeconds: normalizeTimeout(draft.timeoutSeconds),
            sensitiveTools: splitTools(draft.sensitiveTools).join(', ')
        };
    }
    const stored = conversationId ? data?.hitl : null;
    return {
        mode: conversationId
            ? normalizeMode(stored?.mode, stored?.enabled)
            : normalizeMode(data?.defaultMode),
        reviewer: normalizeReviewer(conversationId ? stored?.reviewer : data?.defaultReviewer),
        timeoutSeconds: normalizeTimeout(conversationId
            ? stored?.timeoutSeconds ?? data?.defaultTimeoutSeconds
            : data?.defaultTimeoutSeconds),
        sensitiveTools: conversationId
            ? sessionToolsForDisplay(stored?.sensitiveTools, data?.hitlGlobalToolWhitelist)
            : DEFAULT_HITL_SESSION_TOOL_WHITELIST
    };
}

function requestFromForm(form) {
    return {
        enabled: form.mode !== 'off',
        mode: form.mode,
        reviewer: form.reviewer,
        sensitiveTools: splitTools(form.sensitiveTools),
        timeoutSeconds: form.timeoutSeconds
    };
}

function SettingSelect({ label, ...props }) {
    const id = useId();
    return (
        <div className="chat-setting-field">
            <Text id={id} strong>{label}</Text>
            <Select aria-labelledby={id} {...props} />
        </div>
    );
}

// ExecDeviceSettings 是阶段九"执行设备"选择器: 列 VPS(默认) + 各在线/离线执行节点,
// 可选执行设备(写后端路由), 并给节点编辑备注名/标签。自成一体(自取数据), 内嵌在模型设置弹层里。
function ExecDeviceSettings({ disabled, conversationId }) {
    const t = useT();
    const labelId = useId();
    const { hasPermission } = useAuth();
    const canTrust = hasPermission('chat:write');
    // 有 conversationId 就按会话查/设执行设备(每个对话独立, 不互相覆盖); 新对话/无 id 时走全局。
    const convQuery = conversationId ? `?conversation_id=${encodeURIComponent(conversationId)}` : '';
    const devices = useResource(() => api.get(`/enhanced/exec/devices${convQuery}`), [conversationId]);
    const [editing, setEditing] = useState(false);
    const [name, setName] = useState('');
    const [labels, setLabels] = useState('');
    const [trustBusy, setTrustBusy] = useState('');
    const [trustTtl, setTrustTtl] = useState(0);
    const list = devices.data?.devices || [];
    const active = devices.data?.active || 'auto';
    const perConversation = Boolean(conversationId);
    const offline = t('chat.execDeviceOffline', null, '离线');
    const trustMark = (d) => {
        if (d.kind !== 'node') return '';
        if (d.trusted) return ' · 🔓' + t('chat.trustFull', null, '全权限');
        if (d.trust_eligible === false) return ' · ⛔' + t('chat.trustLockedFixed', null, '永锁');
        return ' · 🔒' + t('chat.trustLocked', null, '锁死');
    };
    const options = [
        { value: 'auto', label: t('chat.execDeviceAuto', null, '自动（有节点优先，否则 VPS）') },
        ...list.map(d => ({
            value: d.id,
            label: `${d.display_name || d.id}${d.online ? '' : ' · ' + offline}${trustMark(d)}${d.labels && d.labels.length ? ' · ' + d.labels.join('/') : ''}`
        }))
    ];
    const current = list.find(d => d.id === active);
    const nodes = list.filter(d => d.kind === 'node');
    const selectDevice = async (value) => {
        try {
            const body = { device: value };
            if (conversationId) body.conversation_id = conversationId;
            await api.put('/enhanced/exec/select', body);
            await devices.reload({ silent: true });
        } catch (e) { toastError(e); }
    };
    const startEdit = () => {
        setName(current?.display_name || '');
        setLabels((current?.labels || []).join(', '));
        setEditing(true);
    };
    const saveMeta = async () => {
        try {
            await api.put(`/enhanced/exec/devices/${encodeURIComponent(active)}`, {
                display_name: name.trim(),
                labels: labels.split(',').map(x => x.trim()).filter(Boolean)
            });
            setEditing(false);
            await devices.reload({ silent: true });
        } catch (e) { toastError(e); }
    };
    // 阶段十收尾: 把对话框里的 `@<编号> trust_on/off` 指令也做成面板上的按钮(作用域仍是全局 per-node)。
    const toggleTrust = async (device, action) => {
        if (!canTrust) { toastWarning(t('chat.trustNoPerm', null, '没有权限切换执行节点权限')); return; }
        setTrustBusy(device);
        try {
            const resp = await api.post('/enhanced/exec/trust', {
                device,
                action,
                ttl_seconds: action === 'on' ? (Number(trustTtl) || 0) : 0,
                conversation_id: conversationId || ''
            });
            const r = resp?.result || {};
            if (action === 'on') {
                let msg = t('chat.trustOnOk2', null, `✅ 节点 ${device} 已进入全权限模式`);
                if (r.expires_at) msg += ' · ' + t('chat.trustUntil', null, '到期') + ' ' + new Date(r.expires_at).toLocaleTimeString();
                toastSuccess(msg);
            } else {
                toastSuccess(t('chat.trustOffOk2', null, `🔒 节点 ${device} 已回落锁死`));
            }
            await devices.reload({ silent: true });
        } catch (e) {
            toastError(e, t('chat.trustFailed', null, `切换节点 ${device} 权限失败`));
        } finally {
            setTrustBusy('');
        }
    };
    const TTL_OPTIONS = [
        { value: 0, label: t('chat.trustTtlNone', null, '不限时长') },
        { value: 1800, label: '30m' },
        { value: 3600, label: '1h' },
        { value: 7200, label: '2h' }
    ];
    return (
        <div className="chat-exec-device">
            <span id={labelId} hidden>{t('chat.execDeviceLabel', null, '执行设备')}</span>
            <Select
                className="chat-reasoning-channel"
                aria-labelledby={labelId}
                value={active}
                optionList={options}
                arrowIcon={<IconChevronRight size="small" />}
                borderless
                onSelect={selectDevice}
                dropdownMatchSelectWidth={false}
                dropdownStyle={{ maxWidth: 'calc(100vw - 32px)' }}
                loading={devices.loading}
                disabled={disabled || devices.loading || Boolean(devices.error)}
            />
            <span className="chat-exec-device-scope">
                {perConversation
                    ? t('chat.execDeviceScopeConv', null, '仅本对话')
                    : t('chat.execDeviceScopeGlobal', null, '全局默认')}
                {current?.egress ? ' · ' + t('chat.execDeviceEgress', null, '出口') + ': ' + current.egress : ''}
            </span>
            {current?.egress?.startsWith('tun2socks') && (
                <span className="chat-exec-device-warn">
                    {t('chat.execDeviceTun2socksHint', null, 'tun2socks 全局出口：原始 SYN 扫描（nmap -sS）会退化成 connect 扫描语义，且有性能代价。要全保真（扫描语义不变）请改用 VPN 整机出口。')}
                </span>
            )}
            {/* 阶段十: 逐主机权限(trust)显著标注 + 指令说明 */}
            {nodes.length > 0 && (
                <div className="chat-exec-trust">
                    <div className="chat-exec-trust-title">{t('chat.trustTitle', null, '节点权限（trust）')}</div>
                    {nodes.map(d => (
                        <div key={d.id} className={`chat-exec-trust-row${d.trusted ? ' is-trusted' : ''}`}>
                            <span className="chat-exec-trust-badge">{d.trusted ? '🔓' : (d.trust_eligible === false ? '⛔' : '🔒')}</span>
                            <code className="chat-exec-trust-id">{d.id}</code>
                            <span className="chat-exec-trust-state">
                                {d.trusted
                                    ? t('chat.trustStateFull', null, '全权限（裸 shell 可用）')
                                    : (d.trust_eligible === false
                                        ? t('chat.trustStateFixed', null, '永久锁死（节点禁止远程放开）')
                                        : t('chat.trustStateLocked', null, '锁死（仅白名单+沙箱）'))}
                                {d.trusted && d.trust_expires_at
                                    ? ' · ' + t('chat.trustUntil', null, '到期') + ' ' + new Date(d.trust_expires_at).toLocaleTimeString()
                                    : ''}
                                {d.trusted && d.trust_actor ? ' · ' + t('chat.trustBy', null, '由') + ' ' + d.trust_actor : ''}
                            </span>
                            {d.trust_eligible !== false && (
                                <span className="chat-exec-trust-actions">
                                    {d.trusted ? (
                                        <Button
                                            size="small"
                                            theme="borderless"
                                            type="danger"
                                            loading={trustBusy === d.id}
                                            disabled={disabled || !canTrust}
                                            onClick={() => toggleTrust(d.id, 'off')}
                                        >
                                            {t('chat.trustLockBtn', null, '锁死')}
                                        </Button>
                                    ) : (
                                        <>
                                            <Select
                                                size="small"
                                                value={trustTtl}
                                                optionList={TTL_OPTIONS}
                                                onChange={setTrustTtl}
                                                disabled={disabled || !canTrust}
                                                dropdownMatchSelectWidth={false}
                                                style={{ width: 96 }}
                                            />
                                            <Button
                                                size="small"
                                                theme="solid"
                                                type="warning"
                                                loading={trustBusy === d.id}
                                                disabled={disabled || !canTrust}
                                                onClick={() => toggleTrust(d.id, 'on')}
                                            >
                                                {t('chat.trustFullBtn', null, '开全权限')}
                                            </Button>
                                        </>
                                    )}
                                </span>
                            )}
                        </div>
                    ))}
                    <div className="chat-exec-trust-hint">
                        {t('chat.trustHint2', null, '点按钮切换全权限/锁死，或在对话框输入 @<节点编号> trust_on / trust_off（可加时长）。仅你本人可切，节点被黑也无法自提权，VPS 不受影响。')}
                    </div>
                </div>
            )}
            <ErrorBanner error={devices.error} onRetry={() => devices.reload()} />
            {active !== 'auto' && active !== 'vps' && !editing && (
                <Button theme="borderless" type="tertiary" size="small" disabled={disabled} onClick={startEdit}>
                    {t('chat.execDeviceRename', null, '备注名/标签')}
                </Button>
            )}
            {editing && (
                <div className="chat-exec-device-edit">
                    <Input size="small" value={name} onChange={setName}
                        placeholder={t('chat.execDeviceNamePh', null, '备注名，如 家里PC-走Tor')} />
                    <Input size="small" value={labels} onChange={setLabels}
                        placeholder={t('chat.execDeviceLabelsPh', null, '标签，逗号分隔，如 linux,家,tor')} />
                    <Button size="small" theme="solid" onClick={saveMeta} disabled={disabled}>
                        {t('common.save', null, '保存')}
                    </Button>
                    <Button size="small" theme="borderless" onClick={() => setEditing(false)}>
                        {t('common.cancel', null, '取消')}
                    </Button>
                </div>
            )}
        </div>
    );
}

export function ModelSettings({ model, busy, canReadConfig, conversationId }) {
    const t = useT();
    const channelLabelId = useId();
    const pickerRef = useRef(null);
    const defaultId = model.config.data?.default_channel;
    const defaultName = defaultId ? modelChannelName(defaultId, model.config.data?.channels?.[defaultId]) : '';
    const defaultLabel = t('chat.aiChannelDefault', null, '跟随默认通道');
    const channelOptions = [
        { value: '', label: defaultName ? `${defaultLabel} · ${defaultName}` : defaultLabel },
        ...modelChannelOptions(model.channels)
    ];
    const reasoningLabels = Object.fromEntries(REASONING_MODES.map(mode => [mode, reasoningSummary(t, mode, '')]));
    const reasoningDisabled = busy || model.overrideBlocked;
    const levels = ['', ...REASONING_EFFORTS];
    const marks = Object.fromEntries(levels.map((effort, index) => [
        index, reasoningSummary(t, effort ? 'on' : 'default', effort)
    ]));
    const resetReasoning = () => {
        model.setMode('default');
        model.setEffort('');
    };
    return (
        <div className={`chat-reasoning-picker${!model.overrideBlocked && model.mode !== 'off' && model.effort === 'ultra' ? ' is-max' : ''}${reasoningDisabled ? ' is-disabled' : ''}`} ref={pickerRef}>
            <div className="chat-reasoning-heading">
                <Dropdown
                    trigger="click"
                    position="bottomLeft"
                    className="chat-reasoning-mode-menu"
                    getPopupContainer={() => pickerRef.current}
                    showTick
                    menu={REASONING_MODES.map(mode => ({
                        node: 'item',
                        name: reasoningLabels[mode],
                        active: model.mode === mode,
                        disabled: reasoningDisabled,
                        onClick: () => mode === 'default' ? resetReasoning() : model.setMode(mode)
                    }))}
                >
                    <Button
                        theme="borderless"
                        type="tertiary"
                        icon={<IconBolt />}
                        className="chat-reasoning-mode"
                        aria-label={t('chat.reasoningModeLabel', null, '模型推理')}
                        title={`${t('chat.reasoningModeLabel', null, '模型推理')} · ${reasoningLabels[model.overrideBlocked ? 'default' : model.mode]}`}
                        disabled={reasoningDisabled}
                    />
                </Dropdown>
                <Text strong className="chat-reasoning-value" role="status">
                    {model.overrideBlocked ? reasoningLabels.default : reasoningSummary(t, model.mode, model.effort)}
                </Text>
                <Button
                    theme="borderless"
                    type="tertiary"
                    icon={<IconUndo />}
                    aria-label={t('chat.reasoningReset', null, '重置推理设置')}
                    title={t('chat.reasoningReset', null, '重置推理设置')}
                    disabled={reasoningDisabled}
                    onClick={resetReasoning}
                />
            </div>
            {canReadConfig ? (
                <>
                    <span id={channelLabelId} hidden>{t('chat.aiChannelLabel', null, 'AI 通道')}</span>
                    <Select
                        className="chat-reasoning-channel"
                        aria-labelledby={channelLabelId}
                        value={model.channel}
                        optionList={channelOptions}
                        renderSelectedItem={option => option.value === ''
                            ? defaultName || t('chat.aiChannelDefaultShort', null, '默认通道')
                            : selectedModelChannelName(option)}
                        arrowIcon={<IconChevronRight size="small" />}
                        borderless
                        onSelect={model.setChannel}
                        dropdownMatchSelectWidth={false}
                        dropdownStyle={{ maxWidth: 'calc(100vw - 32px)' }}
                        loading={model.config.loading}
                        disabled={busy || model.config.loading || Boolean(model.config.error)}
                    />
                    <ErrorBanner error={model.config.error} onRetry={() => model.config.reload()} />
                </>
            ) : <Text type="tertiary" className="chat-reasoning-channel-label">{defaultLabel}</Text>}
            <Slider
                className="chat-reasoning-slider"
                aria-label={t('chat.reasoningEffortLabel', null, '推理强度')}
                min={0}
                max={levels.length - 1}
                step={1}
                marks={marks}
                showMarkLabel={false}
                tipFormatter={value => marks[value]}
                getAriaValueText={value => model.mode === 'off' && !model.overrideBlocked ? reasoningLabels.off : marks[value]}
                value={model.overrideBlocked ? 0 : levels.indexOf(model.effort)}
                disabled={reasoningDisabled || model.mode === 'off'}
                onChange={value => {
                    model.setEffort(levels[value]);
                    model.setMode(value === 0 ? 'default' : model.mode === 'auto' ? 'auto' : 'on');
                }}
            />
            {model.overrideBlocked && (
                <Text type="tertiary" size="small" className="chat-reasoning-hint">
                    {t('chat.reasoningOverrideBlocked', null, '此通道使用系统设置中的推理强度。')}
                </Text>
            )}
            <ExecDeviceSettings disabled={busy} conversationId={conversationId} />
        </div>
    );
}

export default function ChatSettings({
    onClose, narrow, canEnableHitl, conversationId, draftHitl, onDraftHitlChange
}) {
    const t = useT();
    const title = t('chat.hitlTitle', null, '人机协同');
    const [saving, setSaving] = useState(false);
    const [saved, setSaved] = useState(false);
    const [form, setForm] = useState(null);
    const [toolsDirty, setToolsDirty] = useState(false);
    const saveSequence = useRef(0);
    const draftRef = useRef(draftHitl);
    const reviewerId = useId();
    const toolsId = useId();
    draftRef.current = draftHitl;

    const approvals = useResource(
        () => api.get(conversationId ? `/hitl/config/${encodeURIComponent(conversationId)}` : '/hitl/default-config'),
        [conversationId]
    );

    useEffect(() => {
        if (!approvals.data) return;
        setForm(formFromConfig(approvals.data, conversationId, draftRef.current));
        setToolsDirty(false);
    }, [approvals.data, conversationId]);

    const modeLabels = {
        off: t('chat.hitlModeOff', null, '关闭'),
        approval: t('chat.hitlModeApproval', null, '审批模式'),
        review_edit: t('chat.hitlModeReviewEdit', null, '审查编辑')
    };
    const timeoutLabels = {
        60: t('chat.hitlTimeoutOneMinute', null, '1 分钟'),
        300: t('chat.hitlTimeoutFiveMinutes', null, '5 分钟'),
        600: t('chat.hitlTimeoutTenMinutes', null, '10 分钟'),
        0: t('chat.hitlTimeoutUnlimited', null, '不限制')
    };
    const timeoutOptions = HITL_TIMEOUTS.map(value => ({ value, label: timeoutLabels[value] }));
    if (form && !HITL_TIMEOUTS.includes(form.timeoutSeconds)) {
        timeoutOptions.unshift({ value: form.timeoutSeconds, label: `${form.timeoutSeconds}s` });
    }
    const hitlDisabled = !canEnableHitl || saving;

    const persist = async next => {
        const sequence = ++saveSequence.current;
        const hitl = requestFromForm(next);
        setSaving(true);
        setSaved(false);
        try {
            await api.put('/hitl/config', { conversationId, ...hitl });
            if (sequence !== saveSequence.current) return;
            approvals.setData(current => ({ ...current, hitl }));
            setSaved(true);
        } catch (error) {
            if (sequence === saveSequence.current) {
                toastError(error, t('chat.hitlApplyFail', null, '同步到服务器失败'));
                approvals.reload({ silent: true });
            }
        } finally {
            if (sequence === saveSequence.current) setSaving(false);
        }
    };

    const updateConfig = patch => {
        const next = { ...form, ...patch };
        setForm(next);
        setToolsDirty(false);
        setSaved(false);
        if (conversationId) {
            void persist(next);
        } else {
            onDraftHitlChange(requestFromForm(next));
        }
    };

    const updateTools = value => {
        const next = { ...form, sensitiveTools: value };
        setForm(next);
        setToolsDirty(true);
        setSaved(false);
        if (!conversationId) onDraftHitlChange(requestFromForm(next));
    };

    const saveTools = () => {
        if (!toolsDirty || !conversationId || hitlDisabled) return;
        setToolsDirty(false);
        void persist(form);
    };

    return (
        <SideSheet
            visible
            title={title}
            aria-label={title}
            width={narrow ? '100%' : 420}
            closable={!saving}
            maskClosable={!saving}
            closeOnEsc={!saving}
            onCancel={onClose}
        >
            <div className="chat-settings-fields">
                <section className="chat-setting-field chat-setting-hitl">
                    <Text type="tertiary" size="small">
                        {t('chat.sessionSettingsHint', null, '人机协同设置只影响后续消息。')}
                    </Text>
                    {(saving || saved) && (
                        <Text type="tertiary" size="small" role="status">
                            {saving
                                ? t('chat.systemModelSaving', null, '正在保存…')
                                : t('chat.hitlApplyOkSync', null, '人机协同配置已保存并同步到服务器。')}
                        </Text>
                    )}
                    <ErrorBanner error={approvals.error} onRetry={() => approvals.reload()} />
                    {approvals.loading && <Spin />}
                    {form && approvals.data && !approvals.error && (
                        <>
                            <SettingSelect
                                label={t('chat.hitlModeLabel', null, '模式')}
                                value={form.mode}
                                optionList={HITL_MODES.map(value => ({ value, label: modeLabels[value] }))}
                                onSelect={value => updateConfig({ mode: value })}
                                disabled={hitlDisabled}
                            />
                            <div className="chat-setting-field">
                                <Text id={reviewerId} strong>{t('chat.hitlReviewerLabel', null, '审批方')}</Text>
                                <RadioGroup
                                    aria-labelledby={reviewerId}
                                    type="button"
                                    className="chat-setting-reviewer"
                                    value={form.reviewer}
                                    options={[
                                        { value: 'human', label: t('chat.hitlReviewerHuman', null, '人工审批') },
                                        { value: 'audit_agent', label: t('chat.hitlReviewerAgent', null, '审计 Agent') }
                                    ]}
                                    onChange={event => updateConfig({ reviewer: event.target.value })}
                                    disabled={hitlDisabled}
                                />
                                <Text type="tertiary" size="small">
                                    {t('chat.hitlReviewerHint', null, '可在人工与审计 Agent 之间随时切换；规则与白名单不变。人机协同为「关闭」时也可预先选择。')}
                                </Text>
                            </div>
                            <SettingSelect
                                label={t('chat.hitlTimeoutLabel', null, '审批等待时限')}
                                value={form.timeoutSeconds}
                                optionList={timeoutOptions}
                                onSelect={value => updateConfig({ timeoutSeconds: Number(value) })}
                                disabled={hitlDisabled}
                            />
                            <div className="chat-setting-field">
                                <Text id={toolsId} strong>
                                    {t('chat.hitlWhitelistTools', null, '白名单工具（免审批，逗号分隔）')}
                                </Text>
                                <TextArea
                                    aria-labelledby={toolsId}
                                    value={form.sensitiveTools}
                                    placeholder={t('chat.hitlWhitelistPlaceholder', null, '例：read_file, grep 或每行一个工具名（与 config 全局白名单合并）')}
                                    rows={5}
                                    disabled={hitlDisabled}
                                    onChange={updateTools}
                                    onBlur={saveTools}
                                />
                                <Text type="tertiary" size="small">
                                    {t('chat.hitlWhitelistHint', null, '白名单内工具免审批；每行一个或逗号分隔，与 config 全局白名单合并。')}
                                </Text>
                            </div>
                        </>
                    )}
                </section>
            </div>
        </SideSheet>
    );
}
