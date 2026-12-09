/** 运行时护栏：反思器(防卡死) / 沙箱策略 / CUA 窗口护栏 —— enhanced 层运行时开关的网页入口。 */
import { useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Banner, Button, Space, Tabs, Typography } from '@douyinfe/semi-ui';
import { IconRefresh } from '@douyinfe/semi-icons';
import { PageHeader } from '../../components/ui';
import { useAuth } from '../../lib/auth';
import { useT } from '../../lib/i18n';
import ReflectorPanel from './reflector-panel';
import SandboxPanel from './sandbox-panel';
import CuaGuardPanel from './cua-guard-panel';
import './page.css';

const { Text } = Typography;
const TAB_KEYS = ['reflector', 'sandbox', 'cua'];

export default function RuntimeGuardsPage() {
    const t = useT();
    const { hasPermission } = useAuth();
    const canRead = hasPermission('config:read');
    const canWrite = hasPermission('config:write');
    const [params, setParams] = useSearchParams();
    const [refreshKey, setRefreshKey] = useState(0);

    const tabParam = params.get('tab');
    const tab = TAB_KEYS.includes(tabParam) ? tabParam : 'reflector';
    const switchTab = next => {
        const p = new URLSearchParams(params);
        p.set('tab', next);
        setParams(p, { replace: true });
    };

    return (
        <div className="rtg-page">
            <PageHeader
                title={t('nav.runtimeGuards', null, '运行时护栏')}
                description="反思器(防卡死)、执行沙箱、CUA 窗口护栏等运行时开关的查看与操作；切换安全档位时这些也会按档位预设联动。"
                extra={(
                    <Space>
                        <Button icon={<IconRefresh />} onClick={() => setRefreshKey(k => k + 1)}>
                            {t('common.refresh', null, '刷新')}
                        </Button>
                    </Space>
                )}
            >
                {!canWrite && <Text type="tertiary" size="small">当前账号只读，保存操作已禁用。</Text>}
            </PageHeader>

            {!canRead ? (
                <Banner type="warning" bordered description="当前账号缺少 config:read 权限，无法读取运行时护栏配置。" />
            ) : (
                <Tabs type="line" activeKey={tab} onChange={switchTab}>
                    <Tabs.TabPane itemKey="reflector" tab={t('runtimeGuards.tabReflector', null, '反思器')}>
                        {tab === 'reflector' && <ReflectorPanel canWrite={canWrite} refreshKey={refreshKey} />}
                    </Tabs.TabPane>
                    <Tabs.TabPane itemKey="sandbox" tab={t('runtimeGuards.tabSandbox', null, '执行沙箱')}>
                        {tab === 'sandbox' && <SandboxPanel canWrite={canWrite} refreshKey={refreshKey} />}
                    </Tabs.TabPane>
                    <Tabs.TabPane itemKey="cua" tab={t('runtimeGuards.tabCua', null, 'CUA 窗口护栏')}>
                        {tab === 'cua' && <CuaGuardPanel canWrite={canWrite} refreshKey={refreshKey} />}
                    </Tabs.TabPane>
                </Tabs>
            )}
        </div>
    );
}
