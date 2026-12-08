/**
 * 「Claude 订阅号(经桥)」添加渠道入口。
 *
 * 严格边界:登入/授权/凭据抓取全部由用户自己维护的外部程序 claude-bridge 负责,不在本仓库。
 * 本弹窗只做平台侧外壳:
 *   · 手动方式 —— 直接填/粘 桥地址(base_url)、BRIDGE_KEY(api_key)、模型名,保存成一条渠道;
 *   · 一键导入 —— 点按钮由平台后端去调用用户桥的信息/登录接口(登录那一下是桥执行的),
 *                把返回的连接信息自动回填成表单,再保存成一条渠道。
 * 保存后本质就是一条 provider=openai_compatible 的普通渠道,连接测试/拉模型/选模型与其它渠道无异。
 */
import { useEffect, useState } from 'react';
import { Banner, Button, Input, Modal, Select, Space, Tag, Typography } from '@douyinfe/semi-ui';
import { api } from '../../../lib/http';
import { useT } from '../../../lib/i18n';
import { ErrorBanner, toastSuccess } from '../../../components/ui';
import { Hint } from './common';

const { Text } = Typography;

const EMPTY = { channelId: '', name: '', baseUrl: '', apiKey: '', model: '', contextWindow: '', maxCompletion: '' };

function numberOrZero(raw) {
    const value = Number(String(raw).trim());
    return Number.isSafeInteger(value) && value >= 0 ? value : 0;
}

export default function BridgeChannelModal({ visible, existingIds = [], onCancel, onCreated }) {
    const t = useT();
    const [form, setForm] = useState(EMPTY);
    const [models, setModels] = useState([]);
    const [importing, setImporting] = useState(false);
    const [saving, setSaving] = useState(false);
    const [error, setError] = useState(null);
    const [imported, setImported] = useState(false);

    useEffect(() => {
        if (visible) {
            setForm(EMPTY);
            setModels([]);
            setImported(false);
            setError(null);
        }
    }, [visible]);

    const set = (key, value) => setForm(current => ({ ...current, [key]: value }));

    const runImport = async () => {
        if (importing || saving) return;
        if (!form.baseUrl.trim()) {
            setError(new Error(t('bridgeChannel.needBase', null, '请先填写桥地址,再点一键导入')));
            return;
        }
        setImporting(true);
        setError(null);
        try {
            // 登录那一下由桥执行;平台只发起调用并消费返回。
            const draft = await api.post('/enhanced/bridge/import', {
                base_url: form.baseUrl.trim(),
                key: form.apiKey.trim(),
                login: true
            });
            setForm(current => ({
                ...current,
                name: current.name || draft.name || '',
                baseUrl: draft.base_url || current.baseUrl,
                apiKey: draft.api_key || current.apiKey,
                model: draft.model || current.model,
                contextWindow: draft.context_window ? String(draft.context_window) : current.contextWindow,
                maxCompletion: draft.max_completion_tokens ? String(draft.max_completion_tokens) : current.maxCompletion
            }));
            setModels(Array.isArray(draft.models) ? draft.models : []);
            setImported(true);
        } catch (err) {
            setError(err);
        } finally {
            setImporting(false);
        }
    };

    const save = async () => {
        if (saving || importing) return;
        const id = form.channelId.trim();
        if (!id) {
            setError(new Error(t('bridgeChannel.needId', null, '请填写通道 ID')));
            return;
        }
        if (existingIds.includes(id)) {
            setError(new Error(t('bridgeChannel.idExists', null, '该通道 ID 已存在,请换一个')));
            return;
        }
        if (!form.baseUrl.trim() || !form.apiKey.trim() || !form.model.trim()) {
            setError(new Error(t('bridgeChannel.needFields', null, '请填写桥地址、BRIDGE_KEY 和模型名(可用一键导入自动获取)')));
            return;
        }
        setSaving(true);
        setError(null);
        try {
            await api.put('/config', {
                ai_channel: {
                    channel_id: id,
                    create: true,
                    provider: 'openai_compatible',
                    name: form.name.trim() || id,
                    base_url: form.baseUrl.trim(),
                    api_key: form.apiKey.trim(),
                    model: form.model.trim(),
                    context_window: numberOrZero(form.contextWindow),
                    max_completion_tokens: numberOrZero(form.maxCompletion)
                }
            });
            await api.post('/config/apply');
            toastSuccess(t('bridgeChannel.saved', null, '已添加 Claude 订阅号渠道'));
            onCreated?.(id);
        } catch (err) {
            setError(err);
        } finally {
            setSaving(false);
        }
    };

    const locked = importing || saving;

    return (
        <Modal
            title={t('bridgeChannel.title', null, '添加 Claude 订阅号(经桥)渠道')}
            visible={visible}
            onCancel={locked ? undefined : onCancel}
            maskClosable={!locked}
            footer={(
                <Space>
                    <Button disabled={locked} onClick={onCancel}>{t('common.cancel', null, '取消')}</Button>
                    <Button theme="solid" type="primary" loading={saving} disabled={importing} onClick={save}>
                        {t('bridgeChannel.save', null, '保存为渠道')}
                    </Button>
                </Space>
            )}
            width={560}
        >
            <Hint>
                {t('bridgeChannel.intro', null,
                    '登入授权由你自己的桥(claude-bridge)执行,平台不碰登录与凭据。填好桥地址与 BRIDGE_KEY 后,可点「一键登录导入」让桥登录并回填连接信息;也可直接手填保存。保存后连接测试、拉模型、选模型与普通渠道完全一样。')}
            </Hint>

            <div className="settings-probe-form" style={{ marginTop: 12 }}>
                <label className="settings-field">
                    <Text type="tertiary" size="small">{t('bridgeChannel.channelId', null, '通道 ID(唯一标识)')}</Text>
                    <Input value={form.channelId} onChange={v => set('channelId', v)} readOnly={locked} placeholder="claude-sub-main" />
                </label>
                <label className="settings-field">
                    <Text type="tertiary" size="small">{t('settingsBasic.aiChannelName', null, '通道名称')}</Text>
                    <Input value={form.name} onChange={v => set('name', v)} readOnly={locked} placeholder={t('bridgeChannel.namePlaceholder', null, 'Claude 订阅-主力')} />
                </label>
                <label className="settings-field settings-field-wide">
                    <Text type="tertiary" size="small">{t('bridgeChannel.baseUrl', null, '桥地址 / base_url')}</Text>
                    <Input value={form.baseUrl} onChange={v => set('baseUrl', v)} readOnly={locked} placeholder="http://127.0.0.1:8787/v1" />
                </label>
                <label className="settings-field">
                    <Text type="tertiary" size="small">BRIDGE_KEY / api_key</Text>
                    <Input mode="password" autoComplete="new-password" value={form.apiKey} onChange={v => set('apiKey', v)} readOnly={locked} />
                </label>
                <label className="settings-field">
                    <Text type="tertiary" size="small">{t('settingsBasic.model', null, '模型')}</Text>
                    <Input value={form.model} onChange={v => set('model', v)} readOnly={locked} placeholder="claude-opus-4-1" />
                </label>
                <label className="settings-field">
                    <Text type="tertiary" size="small">{t('settingsBasic.contextWindow', null, '模型上下文窗口（Token）')}</Text>
                    <Input value={form.contextWindow} onChange={v => set('contextWindow', v)} inputMode="numeric" readOnly={locked} placeholder="200000" />
                </label>
                <label className="settings-field">
                    <Text type="tertiary" size="small">{t('settingsBasic.maxCompletionTokens', null, '最大输出令牌数')}</Text>
                    <Input value={form.maxCompletion} onChange={v => set('maxCompletion', v)} inputMode="numeric" readOnly={locked} placeholder="32000" />
                </label>
            </div>

            <Space wrap style={{ marginTop: 12 }}>
                <Button loading={importing} disabled={saving} onClick={runImport}>
                    {t('bridgeChannel.import', null, '一键登录导入(经桥)')}
                </Button>
                {imported && <Tag color="green">{t('bridgeChannel.importOk', null, '已从桥导入连接信息')}</Tag>}
            </Space>

            {imported && models.length > 0 && (
                <div style={{ marginTop: 12 }}>
                    <Text type="tertiary" size="small">{t('bridgeChannel.pickModel', { count: models.length }, `桥提供 ${models.length} 个模型,可选一个`)}</Text>
                    <Select
                        filter
                        style={{ width: '100%', marginTop: 4 }}
                        value={models.includes(form.model) ? form.model : undefined}
                        optionList={models.map(id => ({ value: id, label: id }))}
                        onChange={v => set('model', v)}
                        placeholder={t('settingsBasic.modelsListSelectPlaceholder', null, '请选择模型')}
                    />
                </div>
            )}

            {error && <div style={{ marginTop: 12 }}><ErrorBanner error={error} /></div>}
        </Modal>
    );
}
