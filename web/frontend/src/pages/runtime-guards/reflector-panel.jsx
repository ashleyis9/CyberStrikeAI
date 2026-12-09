/** 反思器(Reflector)：自动观察总开关 + 默认熔断阈值配置 + 会话状态。 */
import { useCallback, useEffect, useState } from 'react';
import { Button, InputNumber, Space, Switch, Tag, Typography } from '@douyinfe/semi-ui';
import { IconRefresh } from '@douyinfe/semi-icons';
import { ErrorBanner, SectionCard, toastError, toastSuccess } from '../../components/ui';
import { useResource } from '../../components/hooks';
import { api } from '../../lib/http';
import { useT } from '../../lib/i18n';

const { Text } = Typography;

// 数值阈值字段（整数）。顺序即展示顺序。
const FIELDS = [
    ['repeat_change_threshold', '重复→换策略阈值', '同一动作连续重复达到该次数即建议换策略'],
    ['repeat_halt_threshold', '重复→熔断阈值', '同一动作连续重复达到该次数即熔断（应 ≥ 换策略阈值）'],
    ['oscillation_window', '振荡观察窗口', '在最近 N 个动作内统计是否在小集合里来回打转'],
    ['oscillation_distinct', '振荡判定不同动作数', '窗口已满且不同动作数 ≤ 该值→换策略'],
    ['no_progress_change', '无进展→换策略', '连续「无新进展」动作达到该数→换策略'],
    ['no_progress_halt', '无进展→熔断', '连续「无新进展」动作达到该数→熔断'],
    ['error_streak_change', '连续失败→换策略', '连续失败达到该数→换策略'],
    ['error_streak_halt', '连续失败→熔断', '连续失败达到该数→熔断'],
    ['max_actions', '单任务动作总上限', '单任务累计动作数硬上限→熔断（总量熔断）'],
    ['history_cap', '历史保留上限', '内部保留的动作历史条数（仅用于窗口统计，≤0 回落安全默认）']
];

export default function ReflectorPanel({ canWrite, refreshKey = 0 }) {
    const t = useT();
    const cfgRes = useResource(() => api.get('/enhanced/reflector/config'), [refreshKey]);
    const statusRes = useResource(() => api.get('/enhanced/reflector/status'), [refreshKey]);

    const [form, setForm] = useState(null);
    const [wallClockSec, setWallClockSec] = useState(0);
    const [autoObserve, setAutoObserve] = useState(false);
    const [savingCfg, setSavingCfg] = useState(false);
    const [savingAuto, setSavingAuto] = useState(false);

    useEffect(() => {
        if (!cfgRes.data) return;
        setForm({ ...cfgRes.data });
        setWallClockSec(Math.round((Number(cfgRes.data.max_wall_clock_ns) || 0) / 1e9));
    }, [cfgRes.data]);

    useEffect(() => {
        if (statusRes.data) setAutoObserve(Boolean(statusRes.data.autoObserve));
    }, [statusRes.data]);

    const setField = (key, value) => setForm(current => ({ ...current, [key]: Math.max(0, Number(value) || 0) }));

    const saveConfig = useCallback(async () => {
        if (!form) return;
        setSavingCfg(true);
        try {
            const payload = { ...form, max_wall_clock_ns: Math.max(0, Math.round(wallClockSec) * 1e9) };
            const next = await api.put('/enhanced/reflector/config', payload);
            toastSuccess('反思器配置已保存');
            if (next) {
                setForm({ ...next });
                setWallClockSec(Math.round((Number(next.max_wall_clock_ns) || 0) / 1e9));
            }
            cfgRes.reload({ silent: true });
        } catch (error) {
            toastError(error, '保存反思器配置失败');
        } finally {
            setSavingCfg(false);
        }
    }, [form, wallClockSec, cfgRes]);

    const toggleAuto = useCallback(async value => {
        setSavingAuto(true);
        setAutoObserve(value);
        try {
            const next = await api.put('/enhanced/reflector/auto_observe', { enabled: value });
            setAutoObserve(Boolean(next?.enabled));
            toastSuccess(value ? '已开启自动观察' : '已关闭自动观察');
            statusRes.reload({ silent: true });
        } catch (error) {
            setAutoObserve(!value);
            toastError(error, '切换自动观察失败');
        } finally {
            setSavingAuto(false);
        }
    }, [statusRes]);

    const sessionCount = statusRes.data?.sessions ? Object.keys(statusRes.data.sessions).length : 0;

    return (
        <div className="rtg-panel">
            <SectionCard
                title="自动观察"
                description="开启后反思器观察主循环的每次工具调用，检测重复/无进展/失败连发/振荡并给出换策略或熔断建议；默认关闭（只观察不打断主循环）。"
                extra={(
                    <Button size="small" icon={<IconRefresh />} theme="borderless" onClick={() => statusRes.reload()} loading={statusRes.loading}>
                        {t('common.refresh', null, '刷新')}
                    </Button>
                )}
            >
                <ErrorBanner error={statusRes.error} onRetry={() => statusRes.reload()} />
                <Space spacing={12} align="center">
                    <Switch checked={autoObserve} loading={savingAuto} disabled={!canWrite} onChange={toggleAuto} />
                    <Text strong>{autoObserve ? '已开启' : '已关闭'}</Text>
                    <Tag size="small" color="grey">{`当前观察中的任务：${sessionCount}`}</Tag>
                </Space>
            </SectionCard>

            <SectionCard
                title="默认熔断阈值"
                description="反思器的默认判定参数，作用于新任务。切换安全档位时也会按档位预设自动调整这些值。"
                extra={(
                    <Space spacing={8}>
                        <Button size="small" icon={<IconRefresh />} theme="borderless" onClick={() => cfgRes.reload()} loading={cfgRes.loading}>
                            {t('common.refresh', null, '刷新')}
                        </Button>
                        <Button size="small" disabled={!canWrite || !form} loading={savingCfg} onClick={saveConfig}>
                            {t('common.save', null, '保存')}
                        </Button>
                    </Space>
                )}
            >
                <ErrorBanner error={cfgRes.error} onRetry={() => cfgRes.reload()} />
                {form && (
                    <div className="rtg-grid">
                        {FIELDS.map(([key, label, hint]) => (
                            <label className="rtg-field" key={key}>
                                <Text type="tertiary" size="small">{label}</Text>
                                <InputNumber
                                    min={0}
                                    value={Number(form[key]) || 0}
                                    disabled={!canWrite}
                                    onChange={value => setField(key, value)}
                                    style={{ width: '100%' }}
                                />
                                <Text type="tertiary" size="small">{hint}</Text>
                            </label>
                        ))}
                        <label className="rtg-field">
                            <Text type="tertiary" size="small">单任务墙钟时长上限（秒，0=不限）</Text>
                            <InputNumber
                                min={0}
                                value={wallClockSec}
                                disabled={!canWrite}
                                onChange={value => setWallClockSec(Math.max(0, Number(value) || 0))}
                                style={{ width: '100%' }}
                            />
                            <Text type="tertiary" size="small">单任务运行时长硬上限→熔断（时长熔断）</Text>
                        </label>
                    </div>
                )}
            </SectionCard>
        </div>
    );
}
