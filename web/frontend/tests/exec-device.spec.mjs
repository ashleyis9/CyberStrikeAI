import { test, expect, ready, label, CONVERSATION } from './fixtures.mjs';

// Real-browser check of the 阶段九 "execution device" dropdown that lives inside the
// chat model-settings popover. Mocks the exec-route API so the dropdown, its online/offline
// + egress labels, and the PUT-on-select all exercise the actual React component.
function devicesPayload(active = 'auto') {
    return {
        active,
        devices: [
            { id: 'vps', kind: 'vps', display_name: 'VPS (大脑)', online: true },
            { id: 'kali-01', kind: 'node', display_name: '机房 Kali', online: true, egress: 'tor', labels: ['linux', 'tor'] },
            { id: 'home-box', kind: 'node', display_name: '家里台式', online: false }
        ]
    };
}

async function openModelPopover(page) {
    const main = await ready(page);
    await main.getByRole('button', { name: label('chat.modelSettingsAria', '选择 AI 通道、模型与推理设置') }).click();
    return page.locator('.chat-exec-device');
}

test.describe('execution device selector (阶段九)', () => {
    test('lists devices with online/offline + egress labels and persists the selection', async ({ page, mockApi }) => {
        let active = 'auto';
        mockApi.respond('GET', '/api/enhanced/exec/devices', () => ({ json: devicesPayload(active) }));
        mockApi.respond('PUT', '/api/enhanced/exec/select', ({ body }) => {
            active = body.device;
            return { json: { active } };
        });

        await page.goto('/static/app/#/chat');
        const exec = await openModelPopover(page);
        await expect(exec).toBeVisible();

        const combo = exec.getByRole('combobox');
        await combo.click();
        // Synthetic auto + three devices; offline + egress reflected in labels.
        await expect(page.getByRole('option', { name: /自动/ })).toBeVisible();
        await expect(page.getByRole('option', { name: /机房 Kali.*tor/ })).toBeVisible();
        await expect(page.getByRole('option', { name: /家里台式.*离线/ })).toBeVisible();

        await page.getByRole('option', { name: /机房 Kali/ }).click();
        await expect.poll(() => mockApi.calls('PUT', '/api/enhanced/exec/select').length).toBe(1);
        expect(mockApi.calls('PUT', '/api/enhanced/exec/select')[0].body).toEqual({ device: 'kali-01' });

        // After selecting a node, the remark/label editor becomes available.
        await expect(exec.getByRole('button', { name: label('chat.execDeviceRename', '备注名/标签') })).toBeVisible();
    });

    test('saves an edited remark name and labels for the active node', async ({ page, mockApi }) => {
        mockApi.respond('GET', '/api/enhanced/exec/devices', () => ({ json: devicesPayload('kali-01') }));
        mockApi.respond('PUT', '/api/enhanced/exec/select', { json: { active: 'kali-01' } });
        let saved = null;
        mockApi.respond('PUT', '/api/enhanced/exec/devices/kali-01', ({ body }) => {
            saved = body;
            return { json: { ok: true } };
        });

        await page.goto('/static/app/#/chat');
        const exec = await openModelPopover(page);
        await exec.getByRole('button', { name: label('chat.execDeviceRename', '备注名/标签') }).click();

        const edit = exec.locator('.chat-exec-device-edit');
        await edit.getByPlaceholder(label('chat.execDeviceNamePh', '备注名，如 家里PC-走Tor')).fill('机房主扫描机');
        await edit.getByPlaceholder(label('chat.execDeviceLabelsPh', '标签，逗号分隔，如 linux,家,tor')).fill('linux, 机房, tor');
        await edit.getByRole('button', { name: label('common.save', '保存') }).click();

        await expect.poll(() => mockApi.calls('PUT', '/api/enhanced/exec/devices/kali-01').length).toBe(1);
        expect(saved).toEqual({ display_name: '机房主扫描机', labels: ['linux', '机房', 'tor'] });
    });

    test('scopes the selection to the current conversation when one is open', async ({ page, mockApi }) => {
        mockApi.respond('GET', '/api/agent-loop/tasks', { json: { tasks: [] } });
        mockApi.respond('GET', '/api/enhanced/exec/devices', () => ({ json: { ...devicesPayload('auto'), conversation_id: CONVERSATION.id } }));
        mockApi.respond('PUT', '/api/enhanced/exec/select', ({ body }) => ({ json: { active: body.device, conversation_id: body.conversation_id } }));

        await page.goto(`/static/app/#/chat?conversation=${CONVERSATION.id}`);
        const exec = await openModelPopover(page);
        // The dropdown fetch must carry this conversation's id (per-conversation scope).
        await expect.poll(() => mockApi.calls('GET', '/api/enhanced/exec/devices')
            .some(c => c.query.includes(`conversation_id=${CONVERSATION.id}`))).toBe(true);
        await expect(exec.locator('.chat-exec-device-scope')).toHaveText(/仅本对话/);

        await exec.getByRole('combobox').click();
        await page.getByRole('option', { name: /机房 Kali/ }).click();
        await expect.poll(() => mockApi.calls('PUT', '/api/enhanced/exec/select').length).toBe(1);
        // The select PUT carries the conversation id, so it does not clobber the global default.
        expect(mockApi.calls('PUT', '/api/enhanced/exec/select')[0].body)
            .toEqual({ device: 'kali-01', conversation_id: CONVERSATION.id });
    });

    test('warns that tun2socks degrades raw-SYN scans', async ({ page, mockApi }) => {
        mockApi.respond('GET', '/api/enhanced/exec/devices', () => ({ json: {
            active: 't2s-node',
            devices: [
                { id: 'vps', kind: 'vps', display_name: 'VPS (大脑)', online: true },
                { id: 't2s-node', kind: 'node', display_name: '全局代理机', online: true, egress: 'tun2socks:cs2k-t2s' }
            ]
        } }));
        mockApi.respond('PUT', '/api/enhanced/exec/select', { json: { active: 't2s-node' } });

        await page.goto('/static/app/#/chat');
        const exec = await openModelPopover(page);
        await expect(exec.locator('.chat-exec-device-warn')).toContainText(/nmap -sS|connect 扫描语义/);
    });
});
