/**
 * 两开关控制面：enhanced 层的「档位」与「作用域(scope)」运行时热切。
 * 读 GET /enhanced/status，档位切 PUT /enhanced/gear，作用域切 PUT /enhanced/scope。
 * 这两个开关此前只有配置文件 + API，没有网页入口；本面板把它们补到界面上。
 */
import { useCallback, useEffect, useMemo, useState } from 'react';
import {
    Banner, Button, RadioGroup, Radio, Space, Switch, Tag, TextArea, Typography
} from '@douyinfe/semi-ui';
import { IconRefresh } from '@douyinfe/semi-icons';
import { ErrorBanner, SectionCard, toastError, toastSuccess } from '../../components/ui';
import { useResource } from '../../components/hooks';
import { api } from '../../lib/http';
import { useT } from '../../lib/i18n';
import { parseToolTokens } from './utils';

const { Text } = Typography;

const GEARS = [
    { value: 'aggressive', label: '激进', hint: '无人值守：侦察 + 主动利用全自动，仅硬拦销毁类(destructive)。' },
    { value: 'standard', label: '标准', hint: '侦察类放行，state_change / destructive 走人工审批(有人在回路)。' },
    { value: 'cautious', label: '谨慎', hint: '几乎每个执行动作都过一遍人工审批。' }
];

function gearHint(value) {
    return GEARS.find(item => item.value === value)?.hint || '';
}

export default function SwitchesPanel({ canWrite, refreshKey = 0 }) {
    const t = useT();
    const status = useResource(() => api.get('/enhanced/status'), [refreshKey]);

    const [gear, setGear] = useState('standard');
    const [savingGear, setSavingGear] = useState(false);

    const [scopeEnabled, setScopeEnabled] = useState(false);
    const [entriesText, setEntriesText] = useState('');
    const [savingScope, setSavingScope] = useState(false);
    const [warnings, setWarnings] = useState([]);

    useEffect(() => {
        const data = status.data;
        if (!data) return;
        if (data.gear) setGear(data.gear);
        setScopeEnabled(Boolean(data.scopeEnabled));
        setEntriesText((data.scopeEntries || []).join('\n'));
    }, [status.data]);

    const entries = useMemo(() => parseToolTokens(entriesText), [entriesText]);

    const baselineGear = status.data?.gear || '';
    const gearDirty = Boolean(baselineGear) && gear !== baselineGear;

    const baselineEntries = useMemo(
        () => (status.data?.scopeEntries || []).join('\n'),
        [status.data]
    );
    const scopeDirty = useMemo(() => {
        if (!status.data) return false;
        if (Boolean(status.data.scopeEnabled) !== scopeEnabled) return true;
        return entriesText.trim() !== baselineEntries.trim();
    }, [status.data, scopeEnabled, entriesText, baselineEntries]);

    const saveGear = useCallback(async () => {
        setSavingGear(true);
        try {
            const payload = await api.put('/enhanced/gear', { gear });
            toastSuccess(`档位已切换为「${GEARS.find(g => g.value === payload?.gear)?.label || payload?.gear || gear}」`);
            if (payload?.gear) setGear(payload.gear);
            status.reload({ silent: true });
        } catch (error) {
            toastError(error, '切换档位失败');
        } finally {
            setSavingGear(false);
        }
    }, [gear, status]); // eslint-disable-line react-hooks/exhaustive-deps

    const saveScope = useCallback(async () => {
        setSavingScope(true);
        try {
            const payload = await api.put('/enhanced/scope', { enabled: scopeEnabled, entries });
            setWarnings(Array.isArray(payload?.warnings) ? payload.warnings : []);
            toastSuccess('作用域已保存');
            const next = payload?.status;
            if (next) {
                setScopeEnabled(Boolean(next.scopeEnabled));
                setEntriesText((next.scopeEntries || []).join('\n'));
            }
            status.reload({ silent: true });
        } catch (error) {
            toastError(error, '保存作用域失败');
        } finally {
            setSavingScope(false);
        }
    }, [scopeEnabled, entries, status]); // eslint-disable-line react-hooks/exhaustive-deps

    const scopeStateText = useMemo(() => {
        if (!scopeEnabled) return '关闭 = 不设边界（可打任意目标，自测穿透用）。';
        if (!entries.length) return '开启但清单为空 = 最严：任何目标都算出界，全部拦下送审。';
        return `开启 = 只允许清单内 ${entries.length} 个目标，出界的调用会被拦下。`;
    }, [scopeEnabled, entries.length]);

    return (
        <div className="hitl-switches-panel">
            <SectionCard
                title="档位"
                description="控制整体放行力度；切档会联动调整 HITL 审批模式与高危工具拦截规则，立即生效。"
                extra={(
                    <Space spacing={8}>
                        <Button size="small" icon={<IconRefresh />} theme="borderless" onClick={() => status.reload()} loading={status.loading}>
                            {t('common.refresh', null, '刷新')}
                        </Button>
                        <Button size="small" disabled={!canWrite || !gearDirty} loading={savingGear} onClick={saveGear}>
                            {t('common.save', null, '保存')}
                        </Button>
                    </Space>
                )}
            >
                <ErrorBanner error={status.error} onRetry={() => status.reload()} />
                <div className="hitl-field hitl-field-wide">
                    <Space spacing={10} align="center" wrap>
                        <RadioGroup
                            type="button"
                            value={gear}
                            disabled={!canWrite}
                            onChange={event => setGear(event.target.value)}
                        >
                            {GEARS.map(item => (
                                <Radio key={item.value} value={item.value}>{item.label}</Radio>
                            ))}
                        </RadioGroup>
                        {gearDirty && <Tag size="small" color="amber">有未保存修改</Tag>}
                    </Space>
                    <Text type="tertiary" size="small">{gearHint(gear)}</Text>
                    {status.data?.hitlMode && (
                        <Text type="tertiary" size="small">{`当前 HITL 模式：${status.data.hitlMode}`}</Text>
                    )}
                </div>
            </SectionCard>

            <SectionCard
                title="作用域 (scope)"
                description="目标边界开关。开启后工具的目标必须全部落在授权清单内，否则调用被拦下。"
                extra={(
                    <Space spacing={8}>
                        <Button size="small" disabled={!canWrite || !scopeDirty} loading={savingScope} onClick={saveScope}>
                            {t('common.save', null, '保存')}
                        </Button>
                    </Space>
                )}
            >
                <div className="hitl-field hitl-field-wide">
                    <Space spacing={10} align="center">
                        <Switch
                            checked={scopeEnabled}
                            disabled={!canWrite}
                            onChange={value => setScopeEnabled(value)}
                        />
                        <Text strong>{scopeEnabled ? '已开启' : '已关闭'}</Text>
                        {scopeDirty && <Tag size="small" color="amber">有未保存修改</Tag>}
                    </Space>
                    <Text type={scopeEnabled && !entries.length ? 'warning' : 'tertiary'} size="small">
                        {scopeStateText}
                    </Text>
                </div>

                <div className="hitl-field hitl-field-wide">
                    <span className="hitl-field-label">授权目标清单</span>
                    <Text type="tertiary" size="small">
                        每行一个，支持 CIDR / 单 IP / 域名 / 带 scheme 的 URL / 通配符，例如 10.0.1.0/24、*.lab.local、scanme.nmap.org。
                    </Text>
                    <TextArea
                        rows={8}
                        value={entriesText}
                        spellCheck={false}
                        disabled={!canWrite}
                        className="hitl-whitelist-textarea"
                        placeholder={'10.0.1.0/24\n192.168.56.0/24\n*.lab.local\nscanme.nmap.org'}
                        onChange={value => setEntriesText(value)}
                    />
                    <Text type="tertiary" size="small">{`共 ${entries.length} 条`}</Text>
                    {entries.length > 0 && (
                        <div className="hitl-whitelist-tags">
                            {entries.map(item => <Tag key={item} size="small" color="grey">{item}</Tag>)}
                        </div>
                    )}
                </div>

                {warnings.length > 0 && (
                    <Banner
                        type="warning"
                        bordered
                        className="hitl-switches-warnings"
                        description={(
                            <div>
                                <Text strong size="small">保存时的提示：</Text>
                                <ul style={{ margin: '4px 0 0', paddingLeft: 18 }}>
                                    {warnings.map((w, idx) => <li key={idx}><Text size="small">{w}</Text></li>)}
                                </ul>
                            </div>
                        )}
                    />
                )}
            </SectionCard>
        </div>
    );
}
