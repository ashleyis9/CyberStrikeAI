import { test, expect, ready, UI_PERMISSIONS } from './fixtures.mjs';

function modelConfig() {
    return {
        ai: {
            default_channel: 'primary',
            channels: {
                primary: { provider: 'openai', model: 'primary-model', base_url: 'https://primary.example.test', api_key: '********' }
            }
        },
        tools: []
    };
}

test.describe('Claude subscription (bridge) channel', () => {
    test.use({ appPermissions: [...UI_PERMISSIONS, 'config:write'] });

    test('one-click import fills the form and creates an openai_compatible channel', async ({ page, mockApi }) => {
        const config = modelConfig();
        mockApi.respond('GET', '/api/config', () => ({ json: config }));
        mockApi.respond('POST', '/api/enhanced/bridge/import', ({ body }) => {
            // Platform only triggers the call; the bridge performed the login.
            expect(body.login).toBe(true);
            expect(body.base_url).toBe('http://127.0.0.1:8787');
            return { json: {
                provider: 'openai_compatible',
                base_url: 'http://127.0.0.1:8787/v1',
                api_key: 'sk-bridge-xyz',
                model: 'claude-opus-4-1',
                models: ['claude-opus-4-1', 'claude-sonnet-4-5'],
                context_window: 200000,
                max_completion_tokens: 32000,
                name: ''
            } };
        });
        mockApi.respond('PUT', '/api/config', ({ body }) => {
            const { channel_id, create, provider, base_url, api_key, model } = body.ai_channel;
            expect(create).toBe(true);
            expect(provider).toBe('openai_compatible');
            config.ai.channels[channel_id] = { provider, base_url, api_key, model, name: body.ai_channel.name };
            return { json: {} };
        });
        mockApi.respond('POST', '/api/config/apply', { json: {} });

        await page.goto('/static/app/#/settings?section=models');
        const panel = (await ready(page)).locator('.settings-channel-panel');
        await panel.getByRole('button', { name: '添加 Claude 订阅号' }).click();

        const dialog = page.getByRole('dialog');
        await dialog.getByLabel('通道 ID(唯一标识)', { exact: true }).fill('claude-sub-main');
        await dialog.getByLabel('桥地址 / base_url', { exact: true }).fill('http://127.0.0.1:8787');
        await dialog.getByLabel('BRIDGE_KEY / api_key', { exact: true }).fill('BK123');
        await dialog.getByRole('button', { name: '一键登录导入(经桥)' }).click();

        await expect(dialog.getByText('已从桥导入连接信息', { exact: true })).toBeVisible();
        await expect(dialog.getByLabel('模型', { exact: true })).toHaveValue('claude-opus-4-1');
        await expect(dialog.getByLabel('模型上下文窗口（Token）', { exact: true })).toHaveValue('200000');

        await dialog.getByRole('button', { name: '保存为渠道' }).click();
        await expect.poll(() => mockApi.calls('POST', '/api/config/apply').length).toBe(1);
        expect(config.ai.channels['claude-sub-main'].base_url).toBe('http://127.0.0.1:8787/v1');
        expect(config.ai.channels['claude-sub-main'].model).toBe('claude-opus-4-1');
    });

    test('manual entry creates a channel without calling the bridge', async ({ page, mockApi }) => {
        const config = modelConfig();
        mockApi.respond('GET', '/api/config', () => ({ json: config }));
        mockApi.respond('PUT', '/api/config', ({ body }) => {
            const { channel_id, provider, base_url, api_key, model } = body.ai_channel;
            config.ai.channels[channel_id] = { provider, base_url, api_key, model };
            return { json: {} };
        });
        mockApi.respond('POST', '/api/config/apply', { json: {} });

        await page.goto('/static/app/#/settings?section=models');
        const panel = (await ready(page)).locator('.settings-channel-panel');
        await panel.getByRole('button', { name: '添加 Claude 订阅号' }).click();

        const dialog = page.getByRole('dialog');
        await dialog.getByLabel('通道 ID(唯一标识)', { exact: true }).fill('claude-manual');
        await dialog.getByLabel('桥地址 / base_url', { exact: true }).fill('http://127.0.0.1:8787/v1');
        await dialog.getByLabel('BRIDGE_KEY / api_key', { exact: true }).fill('BKMANUAL');
        await dialog.getByLabel('模型', { exact: true }).fill('claude-opus-4-1');
        await dialog.getByRole('button', { name: '保存为渠道' }).click();

        await expect.poll(() => mockApi.calls('POST', '/api/config/apply').length).toBe(1);
        expect(mockApi.calls('POST', '/api/enhanced/bridge/import')).toEqual([]);
        expect(config.ai.channels['claude-manual'].api_key).toBe('BKMANUAL');
    });

    test('bridge errors surface without crashing the dialog', async ({ page, mockApi }) => {
        const config = modelConfig();
        mockApi.respond('GET', '/api/config', () => ({ json: config }));
        mockApi.respond('POST', '/api/enhanced/bridge/import', { status: 502, json: { error: '连接桥失败(请确认桥已启动且地址正确)' } });

        await page.goto('/static/app/#/settings?section=models');
        const panel = (await ready(page)).locator('.settings-channel-panel');
        await panel.getByRole('button', { name: '添加 Claude 订阅号' }).click();
        const dialog = page.getByRole('dialog');
        await dialog.getByLabel('桥地址 / base_url', { exact: true }).fill('http://127.0.0.1:9999');
        await dialog.getByRole('button', { name: '一键登录导入(经桥)' }).click();
        await expect(dialog.getByText(/连接桥失败/)).toBeVisible();
    });
});
