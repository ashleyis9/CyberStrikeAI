/**
 * 旁路提问的上下文组装:把一个过程块、或一整轮/整段对话,整理成发给模型的纯文本上下文。
 * 块级旁路传单个块;主对话层旁路传当前这一轮的全部块 + 正文。
 */
import { prettyJson } from './stream';

const KIND_LABEL = {
    reasoning: '推理过程',
    tool: '调用工具',
    note: '事件/规划',
    iteration: '迭代',
    usage: '用量'
};

/** 单个过程块 -> {blockKind, blockLabel, blockContent}。*/
export function blockToContext(block) {
    if (!block) return { blockKind: '', blockLabel: '', blockContent: '' };
    const kind = block.kind || '';
    if (kind === 'reasoning') {
        const label = block.label === 'reasoning_chain' ? '推理过程' : '思考过程';
        return { blockKind: 'reasoning', blockLabel: label, blockContent: String(block.text || '') };
    }
    if (kind === 'tool') {
        const name = block.toolName || '未知工具';
        const parts = [];
        const argsText = prettyJson(block.args);
        if (argsText) parts.push(`参数:\n${argsText}`);
        if (block.result) parts.push(`结果:\n${String(block.result)}`);
        if (block.status) parts.push(`状态: ${block.status}`);
        const prefix = block.agentName ? `${block.agentName} · ` : '';
        return {
            blockKind: 'tool',
            blockLabel: `${prefix}调用工具: ${name}`,
            blockContent: parts.join('\n\n')
        };
    }
    if (kind === 'note') {
        const label = String(block.title || '事件').replace(/^[^\p{L}\p{N}]+/u, '').trim() || '事件';
        const parts = [];
        if (block.message) parts.push(String(block.message));
        if (block.data) parts.push(`数据:\n${prettyJson(block.data)}`);
        return { blockKind: 'note', blockLabel: label, blockContent: parts.join('\n\n') };
    }
    return {
        blockKind: kind || 'block',
        blockLabel: KIND_LABEL[kind] || '过程块',
        blockContent: String(block.text || block.message || '')
    };
}

/** 一整轮(blocks + 最终正文) -> 可读的整体上下文文本。供主对话层旁路提问用。*/
export function turnToContextText(blocks, text) {
    const list = Array.isArray(blocks) ? blocks : [];
    const chunks = [];
    list.forEach(block => {
        const { blockLabel, blockContent } = blockToContext(block);
        if (!blockContent || !blockContent.trim()) return;
        chunks.push(`【${blockLabel}】\n${blockContent}`);
    });
    const body = String(text || '').trim();
    if (body) chunks.push(`【助手正文/总结】\n${body}`);
    return chunks.join('\n\n----\n\n');
}

// 主对话层上下文的字符预算:优先保留最近若干轮,裁到安全长度(后端另有硬截断兜底)。
const MAIN_CONTEXT_CHAR_BUDGET = 48000;

/**
 * 把主对话较完整的近期历史整理成上下文文本:按时间顺序取"用户问/助手过程+答",
 * 从最近往回累加直到字符预算用满,保证最近若干轮 + 当前 live 轮一定在内。
 * buildBlocks(message) 由调用方提供(= stream.buildHistoryBlocks),避免本模块依赖它。
 */
export function conversationToContextText({ messages, live, buildBlocks }) {
    const sections = [];
    const list = Array.isArray(messages) ? messages : [];
    list.forEach(m => {
        if (!m || m.role === 'system') return;
        if (m.role === 'user') {
            const c = String(m.content || '').trim();
            if (c) sections.push(`【用户】\n${c}`);
            return;
        }
        // assistant: 过程块 + 正文
        let blocks = [];
        try { blocks = typeof buildBlocks === 'function' ? buildBlocks(m) : []; } catch { blocks = []; }
        const body = turnToContextText(blocks, m.content);
        if (body.trim()) sections.push(`【助手】\n${body}`);
    });
    if (live && ((live.blocks && live.blocks.length) || (live.text && live.text.trim()))) {
        const body = turnToContextText(live.blocks, live.text);
        if (body.trim()) sections.push(`【助手·进行中】\n${body}`);
    }
    // 从最近往回累加到预算用满,再恢复时间顺序。
    const kept = [];
    let used = 0;
    for (let i = sections.length - 1; i >= 0; i -= 1) {
        const s = sections[i];
        if (used + s.length > MAIN_CONTEXT_CHAR_BUDGET && kept.length > 0) break;
        kept.push(s);
        used += s.length;
    }
    kept.reverse();
    return kept.join('\n\n====\n\n');
}

/** 稳定的 scopeId:主对话层固定 "conversation";过程块按 (kind + 内容) 算哈希,刷新后仍指向同一块。*/
export function scopeIdFor(ctx) {
    if (!ctx) return '';
    if (ctx.blockKind === 'conversation') return 'conversation';
    const basis = `${ctx.blockKind || ''}\n${ctx.blockContent || ''}`;
    // djb2
    let h = 5381;
    for (let i = 0; i < basis.length; i += 1) {
        h = ((h << 5) + h + basis.charCodeAt(i)) >>> 0;
    }
    const kind = (ctx.blockKind || 'block').replace(/[^a-z0-9]+/gi, '').slice(0, 12) || 'block';
    return `${kind}-${h.toString(36)}`;
}
