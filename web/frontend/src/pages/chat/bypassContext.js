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
