/**
 * 「Claude 订阅号」添加渠道入口(内嵌登录模块形态)。
 *
 * 严格边界:登录 / OAuth / 凭据 / setup-token / 防封指纹 全部由用户自写的「登录模块」负责,
 * 不在本仓库。本弹窗只做平台侧外壳:
 *   · 手动方式 —— 直接填/粘 base_url、BRIDGE_KEY(api_key)、模型名,保存成一条渠道(不依赖登录模块);
 *   · 一键登录导入 —— 点按钮,平台调用已注册的登录入口(登录由用户模块执行,含邮件授权),
 *                   把返回的连接信息自动回填成表单,再保存成一条渠道。
 * 未注册登录模块时,「一键登录导入」按钮不出现,只保留手动填。
 * 保存后本质就是一条 provider=openai_compatible 的普通渠道,连接测试/拉模型/选模型与其它渠道无异。
 */
import { useEffect, useRef, useState } from 'react';
import { Banner, Button, Input, Modal, Select, Space, Tag, Typography } from '@douyinfe/semi-ui';
import { api } from '../../../lib/http';
import { useT } from '../../../lib/i18n';
import { ErrorBanner, toastSuccess } from '../../../components/ui';
import { Hint } from './common';

const { Text } = Typography;

const EMPTY = { channelId: '', name: '', account: '', baseUrl: '', apiKey: '', model: '', contextWindow: '', maxCompletion: '' };
const POLL_INTERVAL_MS = 3000;
const POLL_MAX_ATTEMPTS = 120; // 约 6 分钟上限,防异步登录永不完成时无限轮询
// 阻塞式(a)登录可能慢(邮件授权+浏览器自动授权,实测上限约 5m30s),这条请求要等够久——
// 默认 api 超时只有 60s 会提前把它掐断。设成略大于平台侧 8 分钟超时,好让平台的 504 文案先回来。
const LOGIN_CLIENT_TIMEOUT_MS = 9 * 60 * 1000;

function numberOrZero(raw) {
    const value = Number(String(raw).trim());
    return Number.isSafeInteger(value) && value >= 0 ? value : 0;
}

export default function SubscriptionChannelModal({ visible, existingIds = [], onCancel, onCreated }) {
    const t = useT();
    const [form, setForm] = useState(EMPTY);
    const [models, setModels] = useState([]);
    const [registered, setRegistered] = useState(null); // null=未知/加载中
    const [loggingIn, setLoggingIn] = useState(false);
    const [saving, setSaving] = useState(false);
    const [error, setError] = useState(null);
    const [imported, setImported] = useState(false);
    const [stage, setStage] = useState('');
    const cancelledRef = useRef(false);
    const pollingProgressRef = useRef(false);

    useEffect(() => {
        if (!visible) return undefined;
        cancelledRef.current = false;
        setForm(EMPTY);
        setModels([]);
        setImported(false);
        setError(null);
        setStage('');
        setRegistered(null);
        api.get('/enhanced/subscription/status')
            .then(r => { if (!cancelledRef.current) setRegistered(!!r.registered); })
            .catch(() => { if (!cancelledRef.current) setRegistered(false); });
        return () => { cancelledRef.current = true; };
    }, [visible]);

    const set = (key, value) => setForm(current => ({ ...current, [key]: value }));

    const fillFromDraft = draft => {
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
    };

    const delay = ms => new Promise(resolve => setTimeout(resolve, ms));

    const newFlowId = () => (crypto?.randomUUID?.() || `flow-${Date.now()}-${Math.random().toString(36).slice(2)}`);

    // 阶段文案:建议取值给中文标签,未知阶段原样显示;detail 若有则优先显示 detail。
    const stageText = (s, detail) => {
        if (detail) return detail;
        const labels = {
            reading_email: t('subChannel.stageReadingEmail', null, '正在读取邮件…'),
            authorizing: t('subChannel.stageAuthorizing', null, '正在授权…'),
            waiting_email: t('subChannel.stageWaitingEmail', null, '等待授权邮件…'),
            done: t('subChannel.stageDone', null, '登录完成')
        };
        return labels[s] || s;
    };

    // 登录进行中并发轮询平台的阶段(由登录模块/适配器按同一 flow_id 上报),拿不到就不显示、回落转圈。
    const pollProgress = async flowId => {
        pollingProgressRef.current = true;
        while (pollingProgressRef.current && !cancelledRef.current) {
            try {
                const r = await api.get('/enhanced/subscription/login/progress', { flow_id: flowId });
                if (r?.found) setStage(stageText(r.stage, r.detail));
            } catch { /* 阶段展示是增强,拿不到就忽略 */ }
            await delay(2000);
        }
    };

    const runLogin = async () => {
        if (loggingIn || saving) return;
        const flowId = newFlowId();
        setLoggingIn(true);
        setError(null);
        setStage('');
        pollProgress(flowId); // 不 await,和登录请求并发
        try {
            // 登录那一下由用户的登录模块执行;平台只发起调用并消费返回。flow_id 让阶段上报与展示对齐。
            let res = await api.post('/enhanced/subscription/login', { account: form.account.trim(), flow_id: flowId }, { timeout: LOGIN_CLIENT_TIMEOUT_MS });
            // 异步方案(b):进行中 → 带 handle 轮询到完成/超时。
            let attempts = 0;
            while (res?.pending && res.handle) {
                if (cancelledRef.current) return;
                if (++attempts > POLL_MAX_ATTEMPTS) {
                    throw new Error(t('subChannel.pollTimeout', null, '登录等待超时,请稍后在渠道里重试,或改用手动填写'));
                }
                await delay(POLL_INTERVAL_MS);
                if (cancelledRef.current) return;
                res = await api.post('/enhanced/subscription/poll', { handle: res.handle });
            }
            if (res?.draft) fillFromDraft(res.draft);
            else throw new Error(t('subChannel.noDraft', null, '登录模块未返回连接信息'));
        } catch (err) {
            if (!cancelledRef.current) setError(err);
        } finally {
            pollingProgressRef.current = false;
            if (!cancelledRef.current) { setLoggingIn(false); setStage(''); }
        }
    };

    const save = async () => {
        if (saving || loggingIn) return;
        const id = form.channelId.trim();
        if (!id) {
            setError(new Error(t('subChannel.needId', null, '请填写通道 ID')));
            return;
        }
        if (existingIds.includes(id)) {
            setError(new Error(t('subChannel.idExists', null, '该通道 ID 已存在,请换一个')));
            return;
        }
        if (!form.baseUrl.trim() || !form.apiKey.trim() || !form.model.trim()) {
            setError(new Error(t('subChannel.needFields', null, '请填写 base_url、BRIDGE_KEY 和模型名(可用一键登录导入自动获取)')));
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
            toastSuccess(t('subChannel.saved', null, '已添加 Claude 订阅号渠道'));
            onCreated?.(id);
        } catch (err) {
            setError(err);
        } finally {
            setSaving(false);
        }
    };

    const locked = loggingIn || saving;

    return (
        <Modal
            title={t('subChannel.title', null, '添加 Claude 订阅号渠道')}
            visible={visible}
            onCancel={locked ? undefined : onCancel}
            maskClosable={!locked}
            footer={(
                <Space>
                    <Button disabled={locked} onClick={onCancel}>{t('common.cancel', null, '取消')}</Button>
                    <Button theme="solid" type="primary" loading={saving} disabled={loggingIn} onClick={save}>
                        {t('subChannel.save', null, '保存为渠道')}
                    </Button>
                </Space>
            )}
            width={560}
        >
            <Hint>
                {t('subChannel.intro', null,
                    '登录授权由你自己的登录模块执行,平台不碰登录与凭据。装好登录模块后可点「一键登录导入」让它登录并回填连接信息(登录含一次邮件授权);也可直接手填保存。保存后连接测试、拉模型、选模型与普通渠道完全一样。')}
            </Hint>

            {registered === false && (
                <Banner
                    type="info"
                    bordered
                    closeIcon={null}
                    style={{ marginTop: 10 }}
                    description={t('subChannel.notRegistered', null, '未检测到已注册的登录模块,当前仅支持手动填写。装好登录模块重启平台后,这里会出现「一键登录导入」。')}
                />
            )}

            <div className="settings-probe-form" style={{ marginTop: 12 }}>
                <label className="settings-field">
                    <Text type="tertiary" size="small">{t('subChannel.channelId', null, '通道 ID(唯一标识)')}</Text>
                    <Input value={form.channelId} onChange={v => set('channelId', v)} readOnly={locked} placeholder="claude-sub-main" />
                </label>
                <label className="settings-field">
                    <Text type="tertiary" size="small">{t('settingsBasic.aiChannelName', null, '通道名称')}</Text>
                    <Input value={form.name} onChange={v => set('name', v)} readOnly={locked} placeholder={t('subChannel.namePlaceholder', null, 'Claude 订阅-主力')} />
                </label>
                {registered && (
                    <label className="settings-field">
                        <Text type="tertiary" size="small">{t('subChannel.account', null, '账号/实例名(传给登录模块,可选)')}</Text>
                        <Input value={form.account} onChange={v => set('account', v)} readOnly={locked} placeholder={t('subChannel.accountPlaceholder', null, '主力')} />
                    </label>
                )}
                <label className="settings-field settings-field-wide">
                    <Text type="tertiary" size="small">{t('subChannel.baseUrl', null, 'base_url')}</Text>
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

            {registered && (
                <Space wrap style={{ marginTop: 12 }}>
                    <Button loading={loggingIn} disabled={saving} onClick={runLogin}>
                        {t('subChannel.login', null, '一键登录导入')}
                    </Button>
                    {loggingIn && <Text type="tertiary" size="small">{stage || t('subChannel.loggingIn', null, '登录进行中,可能需要在邮件里授权…')}</Text>}
                    {imported && !loggingIn && <Tag color="green">{t('subChannel.importOk', null, '已导入连接信息')}</Tag>}
                </Space>
            )}

            {imported && models.length > 0 && (
                <div style={{ marginTop: 12 }}>
                    <Text type="tertiary" size="small">{t('subChannel.pickModel', { count: models.length }, `登录模块提供 ${models.length} 个模型,可选一个`)}</Text>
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
