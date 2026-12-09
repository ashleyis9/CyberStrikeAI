/**
 * 新建模型通道弹窗：填写通道 ID / 名称 / 提供商 / 地址 / 密钥 / 模型等字段，
 * 走 PUT /config {ai_channel:{create:true,...}} 新增一条通道，再 POST /config/apply 生效。
 * 不改对话页的「AI 通道」切换下拉；创建后由父组件选中新通道以便继续测试。
 */
import { useMemo, useState } from 'react';
import { Modal, Input, Select, Space, Typography } from '@douyinfe/semi-ui';
import { api } from '../../../lib/http';
import { useT } from '../../../lib/i18n';
import { normalizeChannelId } from '../../../lib/model-channel';
import { ErrorBanner, toastSuccess } from '../../../components/ui';

const { Text } = Typography;

const PROVIDERS = [
    { value: 'openai_compatible', key: 'settingsProbe.compatible', fallback: '兼容 OpenAI 的接口' },
    { value: 'claude', key: 'settingsBasic.providerClaude', fallback: 'Claude（Anthropic Messages）' }
];

const NUMERIC_FIELDS = ['context_window', 'max_total_tokens', 'max_completion_tokens'];

export default function ChannelCreateModal({ visible, existingIds = [], onCancel, onCreated }) {
    const t = useT();
    const [form, setForm] = useState({
        channel_id: '', name: '', provider: 'openai_compatible',
        base_url: '', api_key: '', model: '',
        context_window: '', max_total_tokens: '', max_completion_tokens: ''
    });
    const [saving, setSaving] = useState(false);
    const [error, setError] = useState(null);

    const set = (key, value) => setForm(current => ({ ...current, [key]: value }));

    const normalizedId = useMemo(
        () => (form.channel_id.trim() ? normalizeChannelId(form.channel_id) : ''),
        [form.channel_id]
    );
    const conflict = normalizedId && existingIds.includes(normalizedId);
    const idChanged = normalizedId && normalizedId !== form.channel_id.trim();

    const reset = () => {
        setForm({
            channel_id: '', name: '', provider: 'openai_compatible',
            base_url: '', api_key: '', model: '',
            context_window: '', max_total_tokens: '', max_completion_tokens: ''
        });
        setError(null);
    };

    const submit = async () => {
        if (!normalizedId) {
            setError(new Error(t('settingsProbe.createNeedId', null, '请填写通道 ID')));
            return;
        }
        if (conflict) {
            setError(new Error(t('settingsProbe.createIdConflict', { id: normalizedId }, `通道 ID「${normalizedId}」已存在`)));
            return;
        }
        const invalid = NUMERIC_FIELDS.find(key => form[key] !== '' && !/^\d+$/.test(String(form[key]).trim()));
        if (invalid) {
            setError(new Error(t('settingsProbe.invalidLimit', { field: invalid }, '请输入非负整数')));
            return;
        }
        const payload = {
            create: true,
            channel_id: form.channel_id.trim(),
            provider: form.provider,
            name: form.name.trim(),
            base_url: form.base_url.trim(),
            api_key: form.api_key,
            model: form.model.trim()
        };
        for (const key of NUMERIC_FIELDS) {
            if (form[key] !== '') payload[key] = Number.parseInt(form[key], 10) || 0;
        }
        setSaving(true);
        setError(null);
        try {
            await api.put('/config', { ai_channel: payload });
            await api.post('/config/apply');
            toastSuccess(t('settingsProbe.createDone', null, '通道已新建'));
            reset();
            onCreated(normalizedId);
        } catch (err) {
            setError(err);
        } finally {
            setSaving(false);
        }
    };

    const cancel = () => {
        if (saving) return;
        reset();
        onCancel();
    };

    const providerOptions = PROVIDERS.map(({ value, key, fallback }) => ({ value, label: t(key, null, fallback) }));

    const field = (label, node, hint) => (
        <label className="settings-field settings-field-wide">
            <Text type="tertiary" size="small">{label}</Text>
            {node}
            {hint && <Text type="tertiary" size="small">{hint}</Text>}
        </label>
    );

    return (
        <Modal
            title={t('settingsProbe.createTitle', null, '新建模型通道')}
            visible={visible}
            onOk={submit}
            onCancel={cancel}
            okText={t('settingsProbe.createOk', null, '新建')}
            cancelText={t('common.cancel', null, '取消')}
            okButtonProps={{ loading: saving, disabled: !normalizedId || conflict }}
            maskClosable={false}
            width={520}
        >
            <div className="settings-probe-form settings-channel-create">
                {field(
                    t('settingsBasic.aiChannelId', null, '通道 ID'),
                    <Input value={form.channel_id} onChange={v => set('channel_id', v)} placeholder="claude-main" />,
                    idChanged
                        ? t('settingsProbe.createIdNormalized', { id: normalizedId }, `将保存为：${normalizedId}`)
                        : t('settingsProbe.createIdHint', null, '唯一标识，只能含小写字母/数字/连字符，其它字符会自动转换。')
                )}
                {field(
                    t('settingsBasic.aiChannelName', null, '通道名称'),
                    <Input value={form.name} onChange={v => set('name', v)} placeholder={normalizedId || t('settingsProbe.createNamePlaceholder', null, '显示名称（可选）')} />
                )}
                {field(
                    t('settingsBasic.apiProvider', null, 'API 提供商'),
                    <Select value={form.provider} onChange={v => set('provider', v)} optionList={providerOptions} style={{ width: '100%' }} />
                )}
                {field(
                    t('settingsBasic.baseUrl', null, 'API 地址'),
                    <Input value={form.base_url} onChange={v => set('base_url', v)} placeholder="https://api.openai.com/v1" />
                )}
                {field(
                    t('settingsBasic.apiKey', null, 'API 密钥'),
                    <Input mode="password" autoComplete="new-password" value={form.api_key} onChange={v => set('api_key', v)} />
                )}
                {field(
                    t('settingsBasic.model', null, '模型'),
                    <Input value={form.model} onChange={v => set('model', v)} placeholder="gpt-4o-mini" />
                )}
                <Space wrap spacing={12}>
                    {field(
                        t('settingsBasic.contextWindow', null, '模型上下文窗口（Token）'),
                        <Input value={form.context_window} onChange={v => set('context_window', v)} inputMode="numeric" placeholder="131072" style={{ width: 160 }} />
                    )}
                    {field(
                        t('settingsBasic.maxCompletionTokens', null, '最大输出令牌数'),
                        <Input value={form.max_completion_tokens} onChange={v => set('max_completion_tokens', v)} inputMode="numeric" placeholder="0" style={{ width: 160 }} />
                    )}
                </Space>
                <Text type="tertiary" size="small">
                    {t('settingsProbe.createAfterHint', null, '新建后可在上方选中该通道，用「测试连接 / 获取模型列表」验证，或设为默认。')}
                </Text>
                {error && <ErrorBanner error={error} />}
            </div>
        </Modal>
    );
}
