export function modelChannelName(id, channel) {
    return channel?.name?.trim() || id;
}

export function modelChannelOptions(channels) {
    const options = channels.map(([value, channel]) => ({ value, name: modelChannelName(value, channel) }));
    const counts = new Map();
    for (const { name } of options) {
        counts.set(name, (counts.get(name) || 0) + 1);
    }
    return options.map(({ value, name }) => ({
        value,
        name,
        label: counts.get(name) > 1 ? `${name} · ID ${value}` : name
    }));
}

export function selectedModelChannelName(option) {
    return option.name || option.label;
}

// 与后端 config.NormalizeAIChannelID 对齐：小写、下划线转连字符、非字母数字转连字符、
// 去掉首尾连字符，空串回落为 "default"。用于新建通道后在前端选中正确的通道键。
export function normalizeChannelId(raw) {
    const lowered = String(raw || '').toLowerCase().replace(/_/g, '-');
    const collapsed = lowered.replace(/[^a-z0-9]+/g, '-');
    const trimmed = collapsed.replace(/^-+|-+$/g, '');
    return trimmed || 'default';
}
