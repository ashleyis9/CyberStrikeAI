/**
 * 旁路提问(side-channel ask):针对某个过程块、或整段当前上下文,就地追问、讨论。
 *
 * 语义(与后端 enhanced/bypass 对齐):
 *   - 附属旁路:问答不写进主对话历史,不打断/不影响主任务——主任务照跑。
 *   - 带上下文:把该块(或当前整轮)内容作为上下文连同问题发给模型。
 *   - 多轮:同一个弹层里可以接着追问,历史由本组件在前端持有(关闭即清空)。
 *   - 复用渠道:走当前对话选中的 AI 渠道(与主对话同一套中转站/模型)。
 */
import { useCallback, useEffect, useRef, useState } from 'react';
import { Button, Input, Popover, Spin, Typography } from '@douyinfe/semi-ui';
import { IconHelpCircle, IconClose, IconSend } from '@douyinfe/semi-icons';
import { api, errorMessage } from '../../lib/http';
import { MarkdownView, toastError } from '../../components/ui';
import { useT } from '../../lib/i18n';
import { scopeIdFor } from './bypassContext';

const { Text } = Typography;

// 与 useModelPreferences 持久化同一个键:旁路提问默认复用当前对话选中的渠道。
function currentChannelId() {
    try {
        return (localStorage.getItem('cyberstrike-chat-ai-channel') || '').trim();
    } catch {
        return '';
    }
}

export default function BypassAsk({
    blockKind = '',
    blockLabel = '',
    getContext,
    conversationId = '',
    triggerLabel,
    triggerVariant = 'pill', // pill | ghost
    stopBubble = false,
    placeholder,
    panelTitle
}) {
    const t = useT();
    const [visible, setVisible] = useState(false);
    const [turns, setTurns] = useState([]); // 展示用:{role, content, error?}
    const [input, setInput] = useState('');
    const [loading, setLoading] = useState(false);
    const historyRef = useRef([]); // 无会话(不落库)时发给后端的临时历史:{role, content}
    const scopeRef = useRef('');   // 本旁路会话的稳定 scopeId(打开时据上下文计算)
    const bodyRef = useRef(null);

    const persistable = Boolean(String(conversationId || '').trim());

    const scrollToEnd = useCallback(() => {
        requestAnimationFrame(() => {
            const el = bodyRef.current;
            if (el) el.scrollTop = el.scrollHeight;
        });
    }, []);

    const resolveCtx = useCallback(() => {
        let ctx = { blockKind, blockLabel, blockContent: '' };
        try {
            if (typeof getContext === 'function') ctx = { ...ctx, ...(getContext() || {}) };
        } catch { /* 上下文组装失败则按空内容 */ }
        return ctx;
    }, [getContext, blockKind, blockLabel]);

    // 打开弹层:据当前上下文定 scopeId;能落库则拉回已存的旁路讨论(可回看)。
    useEffect(() => {
        if (!visible) return;
        const ctx = resolveCtx();
        const scope = scopeIdFor(ctx);
        scopeRef.current = scope;
        if (!persistable || !scope) return;
        let cancelled = false;
        (async () => {
            try {
                const resp = await api.get('/enhanced/bypass/history', { conversationId, scopeId: scope });
                if (cancelled) return;
                const stored = Array.isArray(resp?.turns) ? resp.turns : [];
                if (stored.length) {
                    setTurns(stored.map(x => ({ role: x.role, content: x.content })));
                    historyRef.current = stored.map(x => ({ role: x.role, content: x.content }));
                }
            } catch { /* 拉历史失败不致命,照常可问 */ }
        })();
        return () => { cancelled = true; };
    }, [visible, persistable, conversationId, resolveCtx]);

    const ask = useCallback(async () => {
        const q = input.trim();
        if (!q || loading) return;
        const ctx = resolveCtx();
        const scope = scopeRef.current || scopeIdFor(ctx);
        scopeRef.current = scope;
        const history = historyRef.current.slice();
        setTurns(prev => [...prev, { role: 'user', content: q }]);
        setInput('');
        setLoading(true);
        scrollToEnd();
        try {
            const resp = await api.post('/enhanced/bypass/ask', {
                channelId: currentChannelId(),
                conversationId: persistable ? conversationId : '',
                scopeId: scope,
                blockKind: ctx.blockKind || '',
                blockLabel: ctx.blockLabel || '',
                blockContent: ctx.blockContent || '',
                question: q,
                history
            });
            const returned = Array.isArray(resp?.turns) ? resp.turns : null;
            if (returned && returned.length) {
                const mapped = returned.map(x => ({ role: x.role, content: x.content }));
                historyRef.current = mapped.slice();
                setTurns(mapped);
            } else {
                const answer = String(resp?.answer || '').trim() || t('chat.bypassEmpty', null, '(模型未返回内容)');
                historyRef.current = [...history, { role: 'user', content: q }, { role: 'assistant', content: answer }];
                setTurns(prev => [...prev, { role: 'assistant', content: answer }]);
            }
        } catch (error) {
            const msg = errorMessage(error, t('chat.bypassFailed', null, '旁路提问失败'));
            toastError(error, t('chat.bypassFailed', null, '旁路提问失败'));
            setTurns(prev => [...prev, { role: 'assistant', content: msg, error: true }]);
        } finally {
            setLoading(false);
            scrollToEnd();
        }
    }, [input, loading, resolveCtx, persistable, conversationId, t, scrollToEnd]);

    const reset = useCallback(async () => {
        setTurns([]);
        historyRef.current = [];
        setInput('');
        if (persistable && scopeRef.current) {
            try {
                await api.post('/enhanced/bypass/clear', { conversationId, scopeId: scopeRef.current });
            } catch (error) {
                toastError(error, t('chat.bypassClearFailed', null, '清空旁路讨论失败'));
            }
        }
    }, [persistable, conversationId, t]);

    const label = triggerLabel || t('chat.bypassAsk', null, '旁路提问');
    const title = panelTitle || label;

    const panel = (
        <div className="chat-bypass-panel" onClick={e => e.stopPropagation()}>
            <div className="chat-bypass-head">
                <span className="chat-bypass-title">
                    <IconHelpCircle size="small" /> {title}
                </span>
                <span className="chat-bypass-head-actions">
                    {turns.length > 0 && (
                        <Button size="small" theme="borderless" onClick={reset}>
                            {t('chat.bypassClear', null, '清空')}
                        </Button>
                    )}
                    <Button
                        size="small"
                        theme="borderless"
                        icon={<IconClose />}
                        aria-label={t('common.close', null, '关闭')}
                        onClick={() => setVisible(false)}
                    />
                </span>
            </div>
            <Text size="small" type="tertiary" className="chat-bypass-hint">
                {persistable
                    ? t('chat.bypassHintSaved', null, '就该内容追问,主任务继续运行、不写入主对话;旁路讨论已单独保存,可「清空」。')
                    : t('chat.bypassHint', null, '就该内容追问,主任务继续运行、不写入主对话。')}
            </Text>
            <div className="chat-bypass-body" ref={bodyRef}>
                {turns.length === 0 && !loading && (
                    <div className="chat-bypass-empty">
                        {t('chat.bypassPlaceholderBody', null, '随时问一个问题,根据当前上下文回答。')}
                    </div>
                )}
                {turns.map((turn, index) => (
                    <div
                        key={index}
                        className={`chat-bypass-turn chat-bypass-turn-${turn.role}${turn.error ? ' chat-bypass-turn-error' : ''}`}
                    >
                        {turn.role === 'user'
                            ? <div className="chat-bypass-user">{turn.content}</div>
                            : <MarkdownView content={turn.content} className="chat-bypass-answer" />}
                    </div>
                ))}
                {loading && (
                    <div className="chat-bypass-turn chat-bypass-turn-assistant">
                        <Spin size="small" /> <Text size="small" type="tertiary">{t('chat.bypassThinking', null, '思考中…')}</Text>
                    </div>
                )}
            </div>
            <div className="chat-bypass-input">
                <Input
                    value={input}
                    onChange={setInput}
                    onEnterPress={ask}
                    placeholder={placeholder || t('chat.bypassInputPlaceholder', null, '就这个内容提问…')}
                    disabled={loading}
                    size="small"
                />
                <Button
                    theme="solid"
                    size="small"
                    icon={<IconSend />}
                    onClick={ask}
                    disabled={loading || !input.trim()}
                    loading={loading}
                >
                    {t('chat.bypassSend', null, '提问')}
                </Button>
            </div>
        </div>
    );

    const triggerBtn = triggerVariant === 'ghost'
        ? (
            <Button
                size="small"
                theme="borderless"
                icon={<IconHelpCircle />}
                className="chat-bypass-trigger chat-bypass-trigger-ghost"
            >
                {label}
            </Button>
        )
        : (
            <button type="button" className="chat-bypass-trigger chat-bypass-trigger-pill">
                <IconHelpCircle size="small" /> {label}
            </button>
        );

    return (
        <span
            className="chat-bypass"
            onClick={stopBubble ? (e => e.stopPropagation()) : undefined}
        >
            <Popover
                trigger="click"
                visible={visible}
                onVisibleChange={setVisible}
                content={panel}
                position="bottomRight"
                showArrow
                className="chat-bypass-popover"
            >
                {triggerBtn}
            </Popover>
        </span>
    );
}
