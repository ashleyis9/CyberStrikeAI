/** 沙箱策略：Docker/进程后端状态 + 运行时策略（网络/超时/资源/降权等）热切。 */
import { useCallback, useEffect, useState } from 'react';
import { Button, Input, InputNumber, Space, Switch, Tag, Typography } from '@douyinfe/semi-ui';
import { IconRefresh } from '@douyinfe/semi-icons';
import { ErrorBanner, KeyValueList, SectionCard, toastError, toastSuccess } from '../../components/ui';
import { useResource } from '../../components/hooks';
import { api } from '../../lib/http';
import { useT } from '../../lib/i18n';

const { Text } = Typography;

const BACKEND_LABEL = { docker: 'Docker（强隔离）', process: '进程（弱隔离）', none: '不执行' };

export default function SandboxPanel({ canWrite, refreshKey = 0 }) {
    const t = useT();
    const statusRes = useResource(() => api.get('/enhanced/sandbox/status'), [refreshKey]);

    const [form, setForm] = useState(null);
    const [timeouts, setTimeouts] = useState({ default_timeout_sec: 0, max_timeout_sec: 0 });
    const [saving, setSaving] = useState(false);

    useEffect(() => {
        const policy = statusRes.data?.policy;
        if (!policy) return;
        setForm({ ...policy });
        setTimeouts({
            default_timeout_sec: Math.round((Number(policy.default_timeout_ns) || 0) / 1e9),
            max_timeout_sec: Math.round((Number(policy.max_timeout_ns) || 0) / 1e9)
        });
    }, [statusRes.data]);

    const setField = (key, value) => setForm(current => ({ ...current, [key]: value }));

    const save = useCallback(async () => {
        if (!form) return;
        setSaving(true);
        try {
            const payload = {
                ...form,
                default_timeout_ns: Math.max(0, Math.round(timeouts.default_timeout_sec) * 1e9),
                max_timeout_ns: Math.max(0, Math.round(timeouts.max_timeout_sec) * 1e9)
            };
            const next = await api.put('/enhanced/sandbox/policy', payload);
            toastSuccess('沙箱策略已保存');
            if (next?.policy) {
                setForm({ ...next.policy });
                setTimeouts({
                    default_timeout_sec: Math.round((Number(next.policy.default_timeout_ns) || 0) / 1e9),
                    max_timeout_sec: Math.round((Number(next.policy.max_timeout_ns) || 0) / 1e9)
                });
            }
            statusRes.reload({ silent: true });
        } catch (error) {
            toastError(error, '保存沙箱策略失败');
        } finally {
            setSaving(false);
        }
    }, [form, timeouts, statusRes]);

    const data = statusRes.data;

    return (
        <div className="rtg-panel">
            <SectionCard
                title="沙箱状态"
                description="工具/脚本在隔离沙箱中执行。优先 Docker 强隔离，不可用时按策略回退进程后端。"
                extra={(
                    <Button size="small" icon={<IconRefresh />} theme="borderless" onClick={() => statusRes.reload()} loading={statusRes.loading}>
                        {t('common.refresh', null, '刷新')}
                    </Button>
                )}
            >
                <ErrorBanner error={statusRes.error} onRetry={() => statusRes.reload()} />
                {data && (
                    <KeyValueList
                        columns={3}
                        items={[
                            { label: '当前后端', value: <Tag color={data.active_backend === 'docker' ? 'green' : data.active_backend === 'none' ? 'red' : 'amber'}>{BACKEND_LABEL[data.active_backend] || data.active_backend || '—'}</Tag> },
                            { label: 'Docker 可用', value: data.docker_available ? '是' : '否' },
                            { label: '进程后端', value: data.process_backend ? '可用' : '不可用' }
                        ]}
                    />
                )}
            </SectionCard>

            <SectionCard
                title="沙箱策略"
                description="运行时热切，立即生效。切换安全档位时也会按档位预设自动调整（谨慎档可设为无容器不执行）。"
                extra={(
                    <Button size="small" disabled={!canWrite || !form} loading={saving} onClick={save}>
                        {t('common.save', null, '保存')}
                    </Button>
                )}
            >
                {form && (
                    <div className="rtg-grid">
                        <label className="rtg-field rtg-field-switch">
                            <Space spacing={10} align="center">
                                <Switch checked={!!form.allow_network} disabled={!canWrite} onChange={v => setField('allow_network', v)} />
                                <Text>允许联网（总闸）</Text>
                            </Space>
                            <Text type="tertiary" size="small">关=默认断网；开后单次执行仍需各自申请网络。</Text>
                        </label>
                        <label className="rtg-field rtg-field-switch">
                            <Space spacing={10} align="center">
                                <Switch checked={!!form.allow_process_fallback} disabled={!canWrite} onChange={v => setField('allow_process_fallback', v)} />
                                <Text>允许回退进程后端</Text>
                            </Space>
                            <Text type="tertiary" size="small">关=Docker 不可用时直接报错（要求「无容器不执行」）。</Text>
                        </label>
                        <label className="rtg-field rtg-field-switch">
                            <Space spacing={10} align="center">
                                <Switch checked={!!form.prefer_process} disabled={!canWrite} onChange={v => setField('prefer_process', v)} />
                                <Text>强制使用进程后端</Text>
                            </Space>
                            <Text type="tertiary" size="small">即使 Docker 可用也用进程后端（调试/受限环境）。</Text>
                        </label>
                        <label className="rtg-field">
                            <Text type="tertiary" size="small">默认超时（秒）</Text>
                            <InputNumber min={0} value={timeouts.default_timeout_sec} disabled={!canWrite} onChange={v => setTimeouts(c => ({ ...c, default_timeout_sec: Math.max(0, Number(v) || 0) }))} style={{ width: '100%' }} />
                        </label>
                        <label className="rtg-field">
                            <Text type="tertiary" size="small">最大超时（秒，0=不限）</Text>
                            <InputNumber min={0} value={timeouts.max_timeout_sec} disabled={!canWrite} onChange={v => setTimeouts(c => ({ ...c, max_timeout_sec: Math.max(0, Number(v) || 0) }))} style={{ width: '100%' }} />
                        </label>
                        <label className="rtg-field">
                            <Text type="tertiary" size="small">默认输出字节上限</Text>
                            <InputNumber min={0} value={Number(form.default_max_output_bytes) || 0} disabled={!canWrite} onChange={v => setField('default_max_output_bytes', Math.max(0, Number(v) || 0))} style={{ width: '100%' }} />
                        </label>
                        <label className="rtg-field">
                            <Text type="tertiary" size="small">内存上限（字节，0=不限）</Text>
                            <InputNumber min={0} value={Number(form.memory_bytes) || 0} disabled={!canWrite} onChange={v => setField('memory_bytes', Math.max(0, Number(v) || 0))} style={{ width: '100%' }} />
                        </label>
                        <label className="rtg-field">
                            <Text type="tertiary" size="small">CPU 配额（0=不限）</Text>
                            <InputNumber min={0} step={0.5} value={Number(form.cpus) || 0} disabled={!canWrite} onChange={v => setField('cpus', Math.max(0, Number(v) || 0))} style={{ width: '100%' }} />
                        </label>
                        <label className="rtg-field">
                            <Text type="tertiary" size="small">进程数上限（0=不限）</Text>
                            <InputNumber min={0} value={Number(form.pids_limit) || 0} disabled={!canWrite} onChange={v => setField('pids_limit', Math.max(0, Number(v) || 0))} style={{ width: '100%' }} />
                        </label>
                        <label className="rtg-field">
                            <Text type="tertiary" size="small">Docker 默认镜像</Text>
                            <Input value={form.default_image || ''} disabled={!canWrite} onChange={v => setField('default_image', v)} placeholder="例如 kalilinux/kali-rolling" />
                        </label>
                        <label className="rtg-field">
                            <Text type="tertiary" size="small">降权用户 uid:gid（空=默认 nobody）</Text>
                            <Input value={form.run_user || ''} disabled={!canWrite} onChange={v => setField('run_user', v)} placeholder="65534:65534" />
                        </label>
                    </div>
                )}
            </SectionCard>
        </div>
    );
}
