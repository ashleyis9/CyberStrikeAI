import { test, expect, ready, CONVERSATION } from './fixtures.mjs';

// 1x1 PNG, base64; small enough to inline as a fixture image.
const PNG_BASE64 =
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==';

async function openChat(page, mockApi) {
    mockApi.respond('GET', `/api/conversations/${CONVERSATION.id}`, { json: CONVERSATION });
    let uploadCount = 0;
    mockApi.respond('POST', '/api/chat-uploads', () => {
        uploadCount += 1;
        return { json: { absolutePath: `/srv/chat_uploads/2026-12-08/fixture/upload-${uploadCount}.png` } };
    });
    await page.goto(`/static/app/#/chat?conversation=${CONVERSATION.id}`);
    return ready(page);
}

// Build a File on the page and dispatch a clipboard/drag event carrying it onto the composer box.
async function dispatchFileEvent(page, kind, base64, mime, name) {
    return page.evaluate(({ kind, base64, mime, name }) => {
        const bytes = Uint8Array.from(atob(base64), c => c.charCodeAt(0));
        const file = new File([bytes], name, { type: mime });
        const box = document.querySelector('.chat-composer-box');
        const dt = new DataTransfer();
        dt.items.add(file);
        if (kind === 'paste') {
            box.dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }));
            return;
        }
        box.dispatchEvent(new DragEvent('dragenter', { dataTransfer: dt, bubbles: true, cancelable: true }));
        box.dispatchEvent(new DragEvent('dragover', { dataTransfer: dt, bubbles: true, cancelable: true }));
        box.dispatchEvent(new DragEvent('drop', { dataTransfer: dt, bubbles: true, cancelable: true }));
    }, { kind, base64, mime, name });
}

test('pastes a screenshot into the composer as an uploaded attachment', async ({ page, mockApi }) => {
    const main = await openChat(page, mockApi);
    await dispatchFileEvent(page, 'paste', PNG_BASE64, 'image/png', '');
    const chip = main.locator('.chat-file-chip');
    await expect(chip).toHaveCount(1);
    await expect(chip).toContainText('已上传');
    // Clipboard screenshots arrive without a name; the composer synthesizes one with a .png extension.
    await expect(chip.locator('.chat-file-name')).toHaveText(/\.png$/);
});

test('drops a local file onto the composer as an uploaded attachment', async ({ page, mockApi }) => {
    const main = await openChat(page, mockApi);
    await dispatchFileEvent(page, 'drop', PNG_BASE64, 'image/png', 'evidence.png');
    const chip = main.locator('.chat-file-chip');
    await expect(chip).toHaveCount(1);
    await expect(chip).toContainText('已上传');
    await expect(chip.locator('.chat-file-name')).toHaveText('evidence.png');
});
