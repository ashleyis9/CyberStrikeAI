/**
 * CUA 窗口护栏：禁止图形操作(CUA)触碰某些窗口/应用的 denylist 规则。随档位存活。
 * GET/PUT /enhanced/cua/window_guard {rules:[{id,name,windows[],pattern,message,enabled}]}
 */
import { useCallback, useEffect, useState } from 'react';
import { Button, Input, Space, Switch, TextArea, Tag, Typography } from '@douyinfe/semi-ui';
import { IconPlus, IconDelete, IconRefresh } from '@douyinfe/semi-icons';
import { ErrorBanner, SectionCard, toastError, toastSuccess } from '../../components/ui';
import { useResource } from '../../components/hooks';
import { api } from '../../lib/http';
import { useT } from '../../lib/i18n';

const { Text } = Typography;

function linesToList(text) {
    return String(text || '').split('\n').map(s => s.trim()).filter(Boolean);
}

export default function CuaGuardPanel({ canWrite, refreshKey = 0 }) {
    const t = useT();
    const res = useResource(() => api.get('/enhanced/cua/window_guard'), [refreshKey]);
    const [rules, setRules] = useState([]);
    const [saving, setSaving] = useState(false);

    useEffect(() => {
        const list = Array.isArray(res.data?.rules) ? res.data.rules : [];
        setRules(list.map(r => ({
            id: r.id || '',
            name: r.name || '',
            windowsText: (r.windows || []).join('\n'),
            pattern: r.pattern || '',
            message: r.message || '',
            enabled: r.enabled !== false
        })));
    }, [res.data]);

    const setRule = (idx, patch) => setRules(current => current.map((r, i) => (i === idx ? { ...r, ...patch } : r)));
    const addRule = () => setRules(current => [...current, { id: '', name: '', windowsText: '', pattern: '', message: '', enabled: true }]);
    const removeRule = idx => setRules(current => current.filter((_, i) => i !== idx));

    const save = useCallback(async () => {
        setSaving(true);
        try {
            const payload = {
                rules: rules.map(r => ({
                    id: r.id || undefined,
                    name: r.name || undefined,
                    windows: linesToList(r.windowsText),
                    pattern: r.pattern || undefined,
                    message: r.message || undefined,
                    enabled: r.enabled
                }))
            };
            const next = await api.put('/enhanced/cua/window_guard', payload);
            toastSuccess('CUA 窗口护栏已保存');
            if (Array.isArray(next?.rules)) {
                setRules(next.rules.map(r => ({
                    id: r.id || '', name: r.name || '',
                    windowsText: (r.windows || []).join('\n'),
                    pattern: r.pattern || '', message: r.message || '',
                    enabled: r.enabled !== false
                })));
            }
            res.reload({ silent: true });
        } catch (error) {
            toastError(error, '保存 CUA 窗口护栏失败');
        } finally {
            setSaving(false);
        }
    }, [rules, res]);

    return (
        <div className="rtg-panel">
            <SectionCard
                title="CUA 窗口护栏"
                description="禁止图形操作（CUA）触碰指定窗口/应用（如网银、密码管理器、生产控制台）的拦截清单，命中即拦。切换安全档位不会丢失这些规则。"
                extra={(
                    <Space spacing={8}>
                        <Button size="small" icon={<IconRefresh />} theme="borderless" onClick={() => res.reload()} loading={res.loading}>
                            {t('common.refresh', null, '刷新')}
                        </Button>
                        <Button size="small" icon={<IconPlus />} disabled={!canWrite} onClick={addRule}>
                            新增规则
                        </Button>
                        <Button size="small" theme="solid" type="primary" disabled={!canWrite} loading={saving} onClick={save}>
                            {t('common.save', null, '保存')}
                        </Button>
                    </Space>
                )}
            >
                <ErrorBanner error={res.error} onRetry={() => res.reload()} />
                <Text type="tertiary" size="small">
                    语义为 denylist（命中即拦）。窗口名按字面量匹配（自动转义、大小写不敏感）；需要高级匹配可直接填正则。清单为空表示不限制。
                </Text>
                {rules.length === 0 && (
                    <div className="rtg-empty"><Text type="tertiary">暂无规则。点「新增规则」添加要禁止 CUA 触碰的窗口/应用。</Text></div>
                )}
                <div className="rtg-rules">
                    {rules.map((rule, idx) => (
                        <div className="rtg-rule" key={idx}>
                            <div className="rtg-rule-head">
                                <Space spacing={10} align="center">
                                    <Switch size="small" checked={rule.enabled} disabled={!canWrite} onChange={v => setRule(idx, { enabled: v })} />
                                    <Text size="small" type="tertiary">{rule.enabled ? '启用' : '停用'}</Text>
                                    {rule.id && <Tag size="small" color="grey">{rule.id}</Tag>}
                                </Space>
                                <Button size="small" type="danger" theme="borderless" icon={<IconDelete />} disabled={!canWrite} onClick={() => removeRule(idx)}>
                                    删除
                                </Button>
                            </div>
                            <div className="rtg-grid">
                                <label className="rtg-field">
                                    <Text type="tertiary" size="small">规则名称（可选）</Text>
                                    <Input value={rule.name} disabled={!canWrite} onChange={v => setRule(idx, { name: v })} placeholder="禁止操作网银与密码管理器" />
                                </label>
                                <label className="rtg-field">
                                    <Text type="tertiary" size="small">高级正则（可选）</Text>
                                    <Input value={rule.pattern} disabled={!canWrite} onChange={v => setRule(idx, { pattern: v })} placeholder="(?i)prod(uction)?[- ]?(console|admin)" />
                                </label>
                                <label className="rtg-field rtg-field-wide">
                                    <Text type="tertiary" size="small">窗口/应用名（每行一个）</Text>
                                    <TextArea rows={3} value={rule.windowsText} spellCheck={false} disabled={!canWrite} onChange={v => setRule(idx, { windowsText: v })} placeholder={'Online Banking\n1Password\nBitwarden'} />
                                </label>
                                <label className="rtg-field rtg-field-wide">
                                    <Text type="tertiary" size="small">命中提示（可选）</Text>
                                    <Input value={rule.message} disabled={!canWrite} onChange={v => setRule(idx, { message: v })} placeholder="该窗口禁止 CUA 操作" />
                                </label>
                            </div>
                        </div>
                    ))}
                </div>
            </SectionCard>
        </div>
    );
}
