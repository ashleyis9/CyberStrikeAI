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

async function openDialog(page) {
    await page.goto('/static/app/#/settings?section=models');
    const panel = (await ready(page)).locator('.settings-channel-panel');
    await panel.getByRole('button', { name: '添加 Claude 订阅号' }).click();
    return page.getByRole('dialog');
}

test.describe('Claude subscription channel (embedded login module)', () => {
    test.use({ appPermissions: [...UI_PERMISSIONS, 'config:write'] });

    test('one-click login (blocking) fills the form and creates an openai_compatible channel', async ({ page, mockApi }) => {
        const config = modelConfig();
        mockApi.respond('GET', '/api/config', () => ({ json: config }));
        mockApi.respond('GET', '/api/enhanced/subscription/status', { json: { registered: true } });
        mockApi.respond('GET', '/api/enhanced/subscription/login/progress', { json: { found: false } });
        mockApi.respond('POST', '/api/enhanced/subscription/login', ({ body }) => {
            expect(body.account).toBe('主力');
            return { json: { draft: {
                provider: 'openai_compatible', base_url: 'http://127.0.0.1:8787/v1', api_key: 'sk-sub',
                model: 'claude-opus-4-1', models: ['claude-opus-4-1', 'claude-sonnet-4-5'],
                context_window: 200000, max_completion_tokens: 32000
            } } };
        });
        mockApi.respond('PUT', '/api/config', ({ body }) => {
            const { channel_id, create, provider, base_url, model } = body.ai_channel;
            expect(create).toBe(true);
            expect(provider).toBe('openai_compatible');
            config.ai.channels[channel_id] = { provider, base_url, model };
            return { json: {} };
        });
        mockApi.respond('POST', '/api/config/apply', { json: {} });

        const dialog = await openDialog(page);
        await dialog.getByLabel('通道 ID(唯一标识)', { exact: true }).fill('claude-sub-main');
        await dialog.getByLabel('账号/实例名(传给登录模块,可选)', { exact: true }).fill('主力');
        await dialog.getByRole('button', { name: '一键登录导入' }).click();

        await expect(dialog.getByText('已导入连接信息', { exact: true })).toBeVisible();
        await expect(dialog.getByLabel('模型', { exact: true })).toHaveValue('claude-opus-4-1');
        await expect(dialog.getByLabel('模型上下文窗口（Token）', { exact: true })).toHaveValue('200000');

        await dialog.getByRole('button', { name: '保存为渠道' }).click();
        await expect.poll(() => mockApi.calls('POST', '/api/config/apply').length).toBe(1);
        expect(config.ai.channels['claude-sub-main'].base_url).toBe('http://127.0.0.1:8787/v1');
    });

    test('async login polls until the draft is ready', async ({ page, mockApi }) => {
        const config = modelConfig();
        mockApi.respond('GET', '/api/config', () => ({ json: config }));
        mockApi.respond('GET', '/api/enhanced/subscription/status', { json: { registered: true } });
        mockApi.respond('GET', '/api/enhanced/subscription/login/progress', { json: { found: false } });
        mockApi.respond('POST', '/api/enhanced/subscription/login', { json: { pending: true, handle: 'h-1' } });
        let polls = 0;
        mockApi.respond('POST', '/api/enhanced/subscription/poll', ({ body }) => {
            expect(body.handle).toBe('h-1');
            polls += 1;
            if (polls < 2) return { json: { pending: true, handle: 'h-1' } };
            return { json: { draft: { provider: 'openai_compatible', base_url: 'http://x/v1', api_key: 'k', model: 'claude-opus-4-1' } } };
        });

        const dialog = await openDialog(page);
        await dialog.getByRole('button', { name: '一键登录导入' }).click();
        await expect(dialog.getByText('已导入连接信息', { exact: true })).toBeVisible({ timeout: 15000 });
        await expect(dialog.getByLabel('模型', { exact: true })).toHaveValue('claude-opus-4-1');
        expect(polls).toBeGreaterThanOrEqual(2);
    });

    test('falls back to manual only when no login module is registered', async ({ page, mockApi }) => {
        const config = modelConfig();
        mockApi.respond('GET', '/api/config', () => ({ json: config }));
        mockApi.respond('GET', '/api/enhanced/subscription/status', { json: { registered: false } });
        mockApi.respond('PUT', '/api/config', ({ body }) => {
            const { channel_id, base_url, api_key, model } = body.ai_channel;
            config.ai.channels[channel_id] = { base_url, api_key, model };
            return { json: {} };
        });
        mockApi.respond('POST', '/api/config/apply', { json: {} });

        const dialog = await openDialog(page);
        await expect(dialog.getByText(/未检测到已注册的登录模块/)).toBeVisible();
        await expect(dialog.getByRole('button', { name: '一键登录导入' })).toHaveCount(0);

        await dialog.getByLabel('通道 ID(唯一标识)', { exact: true }).fill('claude-manual');
        await dialog.getByLabel('base_url', { exact: true }).fill('http://127.0.0.1:8787/v1');
        await dialog.getByLabel('BRIDGE_KEY / api_key', { exact: true }).fill('BKMANUAL');
        await dialog.getByLabel('模型', { exact: true }).fill('claude-opus-4-1');
        await dialog.getByRole('button', { name: '保存为渠道' }).click();

        await expect.poll(() => mockApi.calls('POST', '/api/config/apply').length).toBe(1);
        expect(mockApi.calls('POST', '/api/enhanced/subscription/login')).toEqual([]);
        expect(config.ai.channels['claude-manual'].api_key).toBe('BKMANUAL');
    });

    test('login-module errors surface without crashing the dialog', async ({ page, mockApi }) => {
        const config = modelConfig();
        mockApi.respond('GET', '/api/config', () => ({ json: config }));
        mockApi.respond('GET', '/api/enhanced/subscription/status', { json: { registered: true } });
        mockApi.respond('GET', '/api/enhanced/subscription/login/progress', { json: { found: false } });
        mockApi.respond('POST', '/api/enhanced/subscription/login', { status: 502, json: { error: '邮件授权被拒绝' } });

        const dialog = await openDialog(page);
        await dialog.getByRole('button', { name: '一键登录导入' }).click();
        await expect(dialog.getByText(/邮件授权被拒绝/)).toBeVisible();
    });

    test('shows live login stages reported under the flow id', async ({ page, mockApi }) => {
        const config = modelConfig();
        mockApi.respond('GET', '/api/config', () => ({ json: config }));
        mockApi.respond('GET', '/api/enhanced/subscription/status', { json: { registered: true } });
        // 登录阻塞直到我们先放出几个阶段;前端带 flow_id 发起登录,进度轮询用同一个 id。
        let loginFlowId = '';
        let release;
        const gate = new Promise(resolve => { release = resolve; });
        mockApi.respond('POST', '/api/enhanced/subscription/login', async ({ body }) => {
            loginFlowId = body.flow_id;
            await gate;
            return { json: { draft: { provider: 'openai_compatible', base_url: 'http://x/v1', api_key: 'k', model: 'claude-opus-4-1' } } };
        });
        let stage = { found: true, stage: 'reading_email' };
        mockApi.respond('GET', '/api/enhanced/subscription/login/progress', (entry, url) => {
            expect(url.searchParams.get('flow_id')).toBe(loginFlowId);
            return { json: stage };
        });

        const dialog = await openDialog(page);
        await dialog.getByRole('button', { name: '一键登录导入' }).click();
        await expect(dialog.getByText('正在读取邮件…', { exact: true })).toBeVisible();
        stage = { found: true, stage: 'authorizing', detail: '浏览器授权中' };
        await expect(dialog.getByText('浏览器授权中', { exact: true })).toBeVisible();
        release();
        await expect(dialog.getByText('已导入连接信息', { exact: true })).toBeVisible();
    });
});
