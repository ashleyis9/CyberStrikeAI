/**
 * 旁路讨论列表:列出当前对话下全部旁路问答(按 scope 分组),可展开回看、可清空。
 * 后端:GET /enhanced/bypass/scopes、GET /enhanced/bypass/history、POST /enhanced/bypass/clear。
 */
import { useCallback, useEffect, useState } from 'react';
import { Button, Popover, Spin, Typography } from '@douyinfe/semi-ui';
import { IconComment, IconClose } from '@douyinfe/semi-icons';
import { api, errorMessage } from '../../lib/http';
import { MarkdownView, toastError } from '../../components/ui';
import { useT } from '../../lib/i18n';

const { Text } = Typography;

function formatTime(at) {
    if (!at) return '';
    try { return new Date(at).toLocaleString(); } catch { return ''; }
}

export default function BypassList({ conversationId = '' }) {
    const t = useT();
    const [visible, setVisible] = useState(false);
    const [scopes, setScopes] = useState([]);
    const [loading, setLoading] = useState(false);
    const [openId, setOpenId] = useState('');
    const [turns, setTurns] = useState([]);
    const [turnsLoading, setTurnsLoading] = useState(false);
    const convId = String(conversationId || '').trim();

    const loadScopes = useCallback(async () => {
        if (!convId) { setScopes([]); return; }
        setLoading(true);
        try {
            const resp = await api.get('/enhanced/bypass/scopes', { conversationId: convId });
            setScopes(Array.isArray(resp?.scopes) ? resp.scopes : []);
        } catch (error) {
            toastError(error, t('chat.bypassListFailed', null, '加载旁路讨论列表失败'));
        } finally {
            setLoading(false);
        }
    }, [convId, t]);

    useEffect(() => {
        if (!visible) return;
        setOpenId('');
        setTurns([]);
        loadScopes();
    }, [visible, loadScopes]);

    const toggle = useCallback(async scopeId => {
        if (openId === scopeId) { setOpenId(''); setTurns([]); return; }
        setOpenId(scopeId);
        setTurns([]);
        setTurnsLoading(true);
        try {
            const resp = await api.get('/enhanced/bypass/history', { conversationId: convId, scopeId });
            setTurns(Array.isArray(resp?.turns) ? resp.turns : []);
        } catch (error) {
            toastError(error, errorMessage(error, t('chat.bypassListFailed', null, '加载旁路讨论列表失败')));
        } finally {
            setTurnsLoading(false);
        }
    }, [openId, convId, t]);

    const clear = useCallback(async scopeId => {
        try {
            await api.post('/enhanced/bypass/clear', { conversationId: convId, scopeId: scopeId || '' });
            setOpenId('');
            setTurns([]);
            await loadScopes();
        } catch (error) {
            toastError(error, t('chat.bypassClearFailed', null, '清空旁路讨论失败'));
        }
    }, [convId, loadScopes, t]);

    const panel = (
        <div className="chat-bypass-panel" onClick={e => e.stopPropagation()}>
            <div className="chat-bypass-head">
                <span className="chat-bypass-title">
                    <IconComment size="small" /> {t('chat.bypassListTitle', null, '旁路讨论列表')}
                </span>
                <span className="chat-bypass-head-actions">
                    {scopes.length > 0 && (
                        <Button size="small" theme="borderless" onClick={() => clear('')}>
                            {t('chat.bypassClearAll', null, '清空全部')}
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
            <div className="chat-bypass-body">
                {loading && <div className="chat-bypass-empty"><Spin size="small" /></div>}
                {!loading && scopes.length === 0 && (
                    <div className="chat-bypass-empty">
                        {convId
                            ? t('chat.bypassListEmpty', null, '该对话还没有旁路讨论。')
                            : t('chat.bypassListNoConv', null, '请先进入一个对话。')}
                    </div>
                )}
                {!loading && scopes.map(scope => (
                    <div key={scope.scopeId} className="chat-bypass-scope">
                        <div className="chat-bypass-scope-head">
                            <Button size="small" theme="borderless" onClick={() => toggle(scope.scopeId)}>
                                {scope.label || scope.scopeId} · {scope.turns}
                            </Button>
                            <Button size="small" theme="borderless" type="danger" onClick={() => clear(scope.scopeId)}>
                                {t('chat.bypassClear', null, '清空')}
                            </Button>
                        </div>
                        {openId === scope.scopeId && (
                            <div className="chat-bypass-scope-turns">
                                {turnsLoading && <Spin size="small" />}
                                {turns.map((turn, index) => (
                                    <div key={index} className={`chat-bypass-turn chat-bypass-turn-${turn.role}`}>
                                        {turn.role === 'user'
                                            ? <div className="chat-bypass-user">{turn.content}</div>
                                            : <MarkdownView content={turn.content} className="chat-bypass-answer" />}
                                        {turn.at ? <Text size="small" type="tertiary" className="chat-bypass-time">{formatTime(turn.at)}</Text> : null}
                                    </div>
                                ))}
                            </div>
                        )}
                    </div>
                ))}
            </div>
        </div>
    );

    return (
        <span className="chat-bypass">
            <Popover
                trigger="click"
                visible={visible}
                onVisibleChange={setVisible}
                content={panel}
                position="bottomRight"
                showArrow
                className="chat-bypass-popover"
            >
                <Button size="small" theme="borderless" icon={<IconComment />} className="chat-bypass-trigger chat-bypass-trigger-ghost">
                    {t('chat.bypassList', null, '旁路讨论')}
                </Button>
            </Popover>
        </span>
    );
}
