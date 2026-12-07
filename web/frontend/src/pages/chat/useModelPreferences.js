import { useState } from 'react';
import { useResource } from '../../components/hooks';
import { api } from '../../lib/http';

export const REASONING_MODES = ['default', 'off', 'on', 'auto'];
// 8 档（含默认，下面 7 个为实际可选强度）：minimal < low < medium < high < xhigh < max < ultra。
// xhigh/max/ultra 为扩展档位，原样下发给网关；具体是否生效取决于目标模型/网关是否认得这个值，
// 中转站上的 flash/abliterated 等变体可能直接忽略，不保证一定生效。
export const REASONING_EFFORTS = ['minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra'];

export function reasoningSummary(t, mode, effort) {
    if (mode !== 'off' && effort) {
        const labels = { minimal: '最低', low: '低', medium: '中', high: '高', xhigh: '超高', max: '最高', ultra: 'ultra' };
        return t(`chat.reasoningEffortLabels.${effort}`, null, labels[effort]);
    }
    const labels = { default: '跟随系统', off: '关闭', on: '开启', auto: '自动' };
    return t(`chat.reasoningMode${mode[0].toUpperCase()}${mode.slice(1)}`, null, labels[mode]);
}

// The legacy composer stored plain strings under these keys.
function useChatPreference(key, fallback) {
    const [value, setValue] = useState(() => {
        try { return localStorage.getItem(key) ?? fallback; } catch { return fallback; }
    });

    return [value, next => {
        setValue(next);
        try { localStorage.setItem(key, next); } catch { /* storage unavailable */ }
    }];
}

export function useModelPreferences(canReadConfig) {
    const [storedChannel, setChannel] = useChatPreference('cyberstrike-chat-ai-channel', '');
    const [storedMode, setMode] = useChatPreference('cyberstrike-chat-reasoning-mode', 'default');
    const [storedEffort, setEffort] = useChatPreference('cyberstrike-chat-reasoning-effort', '');
    const config = useResource(async () => (await api.get('/config'))?.ai, [canReadConfig], { skip: !canReadConfig });
    const channels = Object.entries(config.data?.channels || {}).sort(([a], [b]) => a.localeCompare(b));
    const normalizedChannel = storedChannel.trim().toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '');
    const channel = channels.find(([id]) => id === storedChannel)?.[0]
        || channels.find(([id]) => id === normalizedChannel)?.[0] || '';
    const channelConfig = config.data?.channels?.[channel || config.data?.default_channel];
    const overrideBlocked = channelConfig?.reasoning?.allow_client_reasoning === false;
    const mode = REASONING_MODES.includes(storedMode) ? storedMode : 'default';
    const effort = REASONING_EFFORTS.includes(storedEffort) ? storedEffort : '';
    const reasoning = {
        mode: mode === 'default' ? undefined : mode,
        effort: mode === 'off' ? undefined : effort || undefined
    };

    return {
        channel, channels, setChannel, config, mode, setMode, effort, setEffort, overrideBlocked,
        waitingForChannel: Boolean(canReadConfig && storedChannel && config.loading),
        request: {
            aiChannelId: canReadConfig ? channel || undefined : undefined,
            reasoning: reasoning.mode || reasoning.effort ? reasoning : undefined
        }
    };
}
