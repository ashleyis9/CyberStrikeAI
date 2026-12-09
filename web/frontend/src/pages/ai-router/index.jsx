/**
 * AI 择优路由控制台：enhanced/ai 层的运行时路由配置 + 用量账本 + 试选调试。
 *   GET/PUT /enhanced/ai/router   启用开关 + 渠道画像 profiles + 任务默认 taskDefaults
 *   GET/DELETE /enhanced/ai/usage 真实用量账本（按渠道的调用数/token/成本）
 *   POST /enhanced/ai/select      手动试跑择优算法
 * 纯配置面板，不改协议。对话页的「AI 通道」切换下拉不受影响。
 */
import { useCallback, useEffect, useMemo, useState } from 'react';
import {
    Banner, Button, Input, InputNumber, Select, Space, Switch, Table, Tag, Typography
} from '@douyinfe/semi-ui';
import { IconPlus, IconDelete, IconRefresh } from '@douyinfe/semi-icons';
import { PageHeader, SectionCard, ErrorBanner, confirmAction, toastError, toastSuccess } from '../../components/ui';
import { useResource } from '../../components/hooks';
import { useAuth } from '../../lib/auth';
import { api } from '../../lib/http';
import { useT } from '../../lib/i18n';
import { modelChannelName } from '../../lib/model-channel';
import './page.css';

const { Text } = Typography;

const TASK_TAGS = [
    { value: 'recon', label: '侦察 recon（偏便宜/快）' },
    { value: 'exploit', label: '漏洞利用 exploit（偏能力强）' },
    { value: 'report', label: '报告 report（偏长上下文）' },
    { value: 'deep_think', label: '深度推理 deep_think' },
    { value: 'cheap', label: '最省钱 cheap' },
    { value: 'default', label: '兜底 default' }
];

function blankProfile() {
    return { channelId: '', taskTags: [], costWeight: 1, priority: 0, inputPricePer1k: 0, outputPricePer1k: 0 };
}

export default function AIRouterPage() {
    const t = useT();
    const { hasPermission } = useAuth();
    const canRead = hasPermission('config:read');
    const canWrite = hasPermission('config:write');

    const routerRes = useResource(() => api.get('/enhanced/ai/router'), [], { skip: !canRead });
    const configRes = useResource(() => api.get('/config'), [], { skip: !canRead });
    const usageRes = useResource(() => api.get('/enhanced/ai/usage'), [], { skip: !canRead });

    const [enabled, setEnabled] = useState(false);
    const [profiles, setProfiles] = useState([]);
    const [taskDefaults, setTaskDefaults] = useState({});
    const [saving, setSaving] = useState(false);

    const [tryTag, setTryTag] = useState('recon');
    const [tryWindow, setTryWindow] = useState(0);
    const [tryResult, setTryResult] = useState(null);
    const [trying, setTrying] = useState(false);

    useEffect(() => {
        const data = routerRes.data;
        if (!data) return;
        setEnabled(Boolean(data.enabled));
        setProfiles(Array.isArray(data.profiles) ? data.profiles.map(p => ({
            channelId: p.channelId || '',
            taskTags: Array.isArray(p.taskTags) ? p.taskTags : [],
            costWeight: Number(p.costWeight) || 0,
            priority: Number(p.priority) || 0,
            inputPricePer1k: Number(p.inputPricePer1k) || 0,
            outputPricePer1k: Number(p.outputPricePer1k) || 0
        })) : []);
        setTaskDefaults(data.taskDefaults && typeof data.taskDefaults === 'object' ? { ...data.taskDefaults } : {});
    }, [routerRes.data]);

    const channels = configRes.data?.ai?.channels || {};
    const channelOptions = useMemo(
        () => Object.entries(channels).map(([id, ch]) => ({ value: id, label: modelChannelName(id, ch) })),
        [channels]
    );

    const setProfile = (idx, patch) => setProfiles(cur => cur.map((p, i) => (i === idx ? { ...p, ...patch } : p)));
    const addProfile = () => setProfiles(cur => [...cur, blankProfile()]);
    const removeProfile = idx => setProfiles(cur => cur.filter((_, i) => i !== idx));
    const setTaskDefault = (tag, channelId) => setTaskDefaults(cur => {
        const next = { ...cur };
        if (channelId) next[tag] = channelId; else delete next[tag];
        return next;
    });

    const save = useCallback(async () => {
        setSaving(true);
        try {
            const payload = {
                enabled,
                profiles: profiles
                    .filter(p => p.channelId.trim())
                    .map(p => ({
                        channelId: p.channelId.trim(),
                        taskTags: p.taskTags,
                        costWeight: Number(p.costWeight) || 0,
                        priority: Number(p.priority) || 0,
                        inputPricePer1k: Number(p.inputPricePer1k) || 0,
                        outputPricePer1k: Number(p.outputPricePer1k) || 0
                    })),
                taskDefaults
            };
            const next = await api.put('/enhanced/ai/router', payload);
            toastSuccess('择优路由配置已保存（运行时生效，重启回落文件配置）');
            if (next) routerRes.reload({ silent: true });
        } catch (error) {
            toastError(error, '保存择优路由配置失败');
        } finally {
            setSaving(false);
        }
    }, [enabled, profiles, taskDefaults, routerRes]);

    const runSelect = useCallback(async () => {
        setTrying(true);
        setTryResult(null);
        try {
            const res = await api.post('/enhanced/ai/select', { taskType: tryTag, requiredContextWindow: Number(tryWindow) || 0 });
            setTryResult(res);
        } catch (error) {
            toastError(error, '试选失败');
        } finally {
            setTrying(false);
        }
    }, [tryTag, tryWindow]);

    const clearUsage = () => confirmAction({
        title: '清空用量账本？',
        content: '将清空所有渠道的累计调用数 / token / 成本统计。',
        okText: '清空',
        onOk: async () => {
            try {
                await api.del('/enhanced/ai/usage');
                toastSuccess('用量账本已清空');
                usageRes.reload({ silent: true });
            } catch (error) {
                toastError(error, '清空用量失败');
            }
        }
    });

    const usageRows = useMemo(() => {
        const usage = usageRes.data?.usage || {};
        return Object.entries(usage).map(([channelId, u]) => ({
            channelId,
            calls: u.calls || 0,
            promptTokens: u.promptTokens || 0,
            completionTokens: u.completionTokens || 0,
            cost: u.cost || 0
        }));
    }, [usageRes.data]);

    if (!canRead) {
        return (
            <div className="airouter-page">
                <PageHeader title={t('nav.aiRouter', null, '模型择优路由')} />
                <Banner type="warning" bordered description="当前账号缺少 config:read 权限，无法读取择优路由配置。" />
            </div>
        );
    }

    return (
        <div className="airouter-page">
            <PageHeader
                title={t('nav.aiRouter', null, '模型择优路由')}
                description="当对话选择「自动」通道时，按任务类型 + 成本 + 上下文需求在多个渠道间择优。显式指定通道不受影响；对话页的「AI 通道」下拉也不变。"
                extra={(
                    <Space>
                        <Button icon={<IconRefresh />} onClick={() => { routerRes.reload(); configRes.reload(); }}>
                            {t('common.refresh', null, '刷新')}
                        </Button>
                        <Button theme="solid" type="primary" loading={saving} disabled={!canWrite} onClick={save}>
                            {t('common.save', null, '保存配置')}
                        </Button>
                    </Space>
                )}
            >
                {!canWrite && <Text type="tertiary" size="small">当前账号只读，保存已禁用。</Text>}
            </PageHeader>

            <SectionCard
                title="择优总开关"
                description="关闭时本层完全不介入（等于只按你显式选择的通道走）；开启后「自动」通道才按下面的画像择优。"
            >
                <ErrorBanner error={routerRes.error} onRetry={() => routerRes.reload()} />
                <Space spacing={12} align="center">
                    <Switch checked={enabled} disabled={!canWrite} onChange={setEnabled} />
                    <Text strong>{enabled ? '已开启' : '已关闭'}</Text>
                </Space>
            </SectionCard>

            <SectionCard
                title="渠道画像"
                description="给参与择优的渠道打标签与定价。未列出的渠道仍可参与择优（走默认权重），只是不会因任务标签命中被优先选中。"
                extra={<Button size="small" icon={<IconPlus />} disabled={!canWrite} onClick={addProfile}>新增画像</Button>}
            >
                <ErrorBanner error={configRes.error} onRetry={() => configRes.reload()} />
                {profiles.length === 0 && <div className="airouter-empty"><Text type="tertiary">暂无画像。点「新增画像」给某个渠道打任务标签/定价。</Text></div>}
                <div className="airouter-profiles">
                    {profiles.map((p, idx) => (
                        <div className="airouter-profile" key={idx}>
                            <div className="airouter-profile-head">
                                <Select
                                    placeholder="选择渠道"
                                    value={p.channelId || undefined}
                                    disabled={!canWrite}
                                    onChange={v => setProfile(idx, { channelId: v })}
                                    optionList={channelOptions}
                                    filter
                                    style={{ minWidth: 200 }}
                                />
                                <Button size="small" type="danger" theme="borderless" icon={<IconDelete />} disabled={!canWrite} onClick={() => removeProfile(idx)}>删除</Button>
                            </div>
                            <div className="airouter-grid">
                                <label className="airouter-field airouter-field-wide">
                                    <Text type="tertiary" size="small">适合的任务标签</Text>
                                    <Select
                                        multiple
                                        filter
                                        allowCreate
                                        value={p.taskTags}
                                        disabled={!canWrite}
                                        onChange={v => setProfile(idx, { taskTags: v })}
                                        optionList={TASK_TAGS}
                                        placeholder="可多选，也可自定义标签"
                                        style={{ width: '100%' }}
                                    />
                                </label>
                                <label className="airouter-field">
                                    <Text type="tertiary" size="small">成本权重（越小越优先，默认 1）</Text>
                                    <InputNumber min={0} step={0.1} value={p.costWeight} disabled={!canWrite} onChange={v => setProfile(idx, { costWeight: Number(v) || 0 })} style={{ width: '100%' }} />
                                </label>
                                <label className="airouter-field">
                                    <Text type="tertiary" size="small">平局决胜优先级（越大越优先）</Text>
                                    <InputNumber min={0} value={p.priority} disabled={!canWrite} onChange={v => setProfile(idx, { priority: Number(v) || 0 })} style={{ width: '100%' }} />
                                </label>
                                <label className="airouter-field">
                                    <Text type="tertiary" size="small">输入单价 / 1K token</Text>
                                    <InputNumber min={0} step={0.01} value={p.inputPricePer1k} disabled={!canWrite} onChange={v => setProfile(idx, { inputPricePer1k: Number(v) || 0 })} style={{ width: '100%' }} />
                                </label>
                                <label className="airouter-field">
                                    <Text type="tertiary" size="small">输出单价 / 1K token</Text>
                                    <InputNumber min={0} step={0.01} value={p.outputPricePer1k} disabled={!canWrite} onChange={v => setProfile(idx, { outputPricePer1k: Number(v) || 0 })} style={{ width: '100%' }} />
                                </label>
                            </div>
                        </div>
                    ))}
                </div>
                <Text type="tertiary" size="small">配了单价且账本已有该渠道用量时，会用「实测每次调用成本」动态覆盖成本权重；否则用上面手填的权重。</Text>
            </SectionCard>

            <SectionCard
                title="任务默认渠道"
                description="为某任务类型强制指定一个优先渠道（该渠道可用才生效，否则退回按评分择优）。留空=不强制。"
            >
                <div className="airouter-grid">
                    {TASK_TAGS.map(tag => (
                        <label className="airouter-field" key={tag.value}>
                            <Text type="tertiary" size="small">{tag.label}</Text>
                            <Select
                                placeholder="（不强制）"
                                value={taskDefaults[tag.value] || undefined}
                                disabled={!canWrite}
                                onChange={v => setTaskDefault(tag.value, v)}
                                optionList={channelOptions}
                                filter
                                showClear
                                style={{ width: '100%' }}
                            />
                        </label>
                    ))}
                </div>
            </SectionCard>

            <SectionCard
                title="试选（调试）"
                description="手动试跑择优算法，看给定任务类型 / 上下文需求下会选中哪个渠道。只读，不影响真实请求。"
                extra={<Button size="small" loading={trying} onClick={runSelect}>试选</Button>}
            >
                <Space wrap spacing={12} align="end">
                    <label className="airouter-field">
                        <Text type="tertiary" size="small">任务类型</Text>
                        <Select value={tryTag} onChange={setTryTag} optionList={TASK_TAGS} filter allowCreate style={{ width: 240 }} />
                    </label>
                    <label className="airouter-field">
                        <Text type="tertiary" size="small">所需上下文窗口（Token，0=不限）</Text>
                        <InputNumber min={0} value={tryWindow} onChange={v => setTryWindow(Number(v) || 0)} style={{ width: 200 }} />
                    </label>
                </Space>
                {tryResult && (
                    <div className="airouter-try-result">
                        {tryResult.ok ? (
                            <Space spacing={8}>
                                <Text>选中渠道：</Text>
                                <Tag color="green">{tryResult.channelId || '—'}</Tag>
                                <Text type="tertiary" size="small">{`（任务类型 ${tryResult.taskType || tryTag}）`}</Text>
                            </Space>
                        ) : (
                            <Banner type="info" bordered closeIcon={null} description="未选中任何渠道（择优未启用，或没有可用候选）。" />
                        )}
                    </div>
                )}
            </SectionCard>

            <SectionCard
                title="用量账本"
                description="各渠道的真实累计用量（由平台调用链上报）。成本按上报时各渠道单价即时折算。"
                extra={(
                    <Space spacing={8}>
                        <Button size="small" icon={<IconRefresh />} theme="borderless" onClick={() => usageRes.reload()} loading={usageRes.loading}>{t('common.refresh', null, '刷新')}</Button>
                        <Button size="small" type="danger" disabled={!canWrite || usageRows.length === 0} onClick={clearUsage}>清空</Button>
                    </Space>
                )}
            >
                <ErrorBanner error={usageRes.error} onRetry={() => usageRes.reload()} />
                <Table
                    dataSource={usageRows}
                    pagination={false}
                    size="small"
                    empty="暂无用量数据"
                    rowKey="channelId"
                    columns={[
                        { title: '渠道', dataIndex: 'channelId' },
                        { title: '调用数', dataIndex: 'calls' },
                        { title: '输入 token', dataIndex: 'promptTokens' },
                        { title: '输出 token', dataIndex: 'completionTokens' },
                        { title: '累计成本', dataIndex: 'cost', render: v => (Number(v) || 0).toFixed(4) }
                    ]}
                />
            </SectionCard>
        </div>
    );
}
