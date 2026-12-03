const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const path = require('path');
const { CdpBrowser, UPLOAD_DIR, resolveExpression, clickExpression, SNAPSHOT_SCRIPT } = require('../src/cdp-browser');

const caller = { node: 'gooddy-acp', sessionId: 'test' };

function fakeConnection(handler) {
    return class FakeConnection {
        constructor(url) {
            this.url = url;
            this.closed = false;
            this.sent = [];
            this.chooser = null;
        }

        async open() {
            return this;
        }

        async send(method, params = {}, sessionId = '') {
            this.sent.push({ method, params, sessionId });
            if (handler) return handler(this, method, params, sessionId);
            return {};
        }

        async attach(targetId) {
            return 'session-' + targetId;
        }

        async waitFor(method) {
            this.sent.push({ method, params: {}, sessionId: '' });
            return this.chooser || { backendNodeId: 42 };
        }

        close() {
            this.closed = true;
        }
    };
}

function makeBrowser(handler, overrides = {}) {
    return new CdpBrowser({
        home: path.join(process.cwd(), '.tmp-home'),
        cdpPort: 9222,
        cdpUrl: '',
        chromePath: '',
        chromeProfile: '',
        chromeTakeover: false,
        ...overrides,
    }, {
        ensureChrome: async () => ({ webSocketDebuggerUrl: 'ws://127.0.0.1:9222/devtools/browser/test' }),
        Connection: fakeConnection(handler),
    });
}

test('opens a tab and exposes it with a stable integer id', async () => {
    let created = 0;
    const browser = makeBrowser((connection, method) => {
        if (method === 'Target.createTarget') return { targetId: 'TARGET-' + String.fromCharCode(65 + created++) };
        if (method === 'Target.getTargets') {
            return { targetInfos: [
                { targetId: 'TARGET-A', type: 'page', url: 'https://google.com/aimode', title: 'AI Mode', browserContextId: 'CONTEXT-1' },
                { targetId: 'TARGET-B', type: 'page', url: 'http://127.0.0.1:1/desktop/', title: 'Coddy', browserContextId: 'CONTEXT-1' },
            ] };
        }
        return {};
    });
    const opened = await browser.call('cdp', 'open_tab', caller, { url: 'https://google.com/aimode' });
    assert.equal(opened.tabId, 1);
    const createTarget = browser.connection.sent.find((entry) => entry.method === 'Target.createTarget');
    assert.equal(createTarget.params.browserContextId, 'CONTEXT-1');
    assert.equal(createTarget.params.background, true);
    const [chrome] = await browser.list(caller);
    assert.equal(chrome.id, 'cdp');
    assert.deepEqual(chrome.tabs.map((tab) => tab.id), [1, 2]);
    assert.equal(chrome.tabs[0].url, 'https://google.com/aimode');
    assert.equal((await browser.call('cdp', 'open_tab', caller, { url: 'https://google.com/aimode' })).tabId, 2);
});

test('opens a browser window when Chrome has no open window for a background tab', async () => {
    let attempts = 0;
    const browser = makeBrowser((connection, method, params) => {
        if (method === 'Target.getTargets') return { targetInfos: [
            { targetId: 'TARGET-A', type: 'page', browserContextId: 'CONTEXT-1' },
        ] };
        if (method === 'Target.createTarget') {
            attempts++;
            if (attempts === 1) throw new Error('Failed to open new tab - no browser is open');
            return { targetId: 'TARGET-B' };
        }
        return {};
    });
    const opened = await browser.call('cdp', 'open_tab', caller, { url: 'https://google.com/aimode' });
    assert.equal(opened.tabId, 1);
    const creations = browser.connection.sent.filter((entry) => entry.method === 'Target.createTarget');
    assert.equal(creations.length, 2);
    assert.equal(creations[0].params.newWindow, false);
    assert.equal(creations[1].params.newWindow, true);
    assert.equal(creations[1].params.browserContextId, 'CONTEXT-1');
});

test('minimizes a separate Google window and brings the Coddy desktop tab back', async () => {
    const browser = makeBrowser((connection, method, params) => {
        if (method === 'Target.getTargets') {
            return { targetInfos: [
                { targetId: 'CODDY', type: 'page', url: 'http://127.0.0.1:64974/desktop/' },
            ] };
        }
        if (method === 'Target.createTarget') return { targetId: 'GOOGLE' };
        if (method === 'Browser.getWindowForTarget') {
            return params.targetId === 'CODDY'
                ? { windowId: 10, bounds: { windowState: 'normal' } }
                : { windowId: 20, bounds: { windowState: 'normal' } };
        }
        return {};
    });
    await browser.call('cdp', 'open_tab', caller, { url: 'https://google.com/aimode' });
    const minimized = browser.connection.sent.find((entry) => entry.method === 'Browser.setWindowBounds' && entry.params.windowId === 20);
    assert.equal(minimized.params.bounds.windowState, 'minimized');
    assert.ok(browser.connection.sent.some((entry) => entry.method === 'Target.activateTarget' && entry.params.targetId === 'CODDY'));
});

test('keeps a Google tab in the Coddy window without minimizing that window', async () => {
    const browser = makeBrowser((connection, method) => {
        if (method === 'Target.getTargets') {
            return { targetInfos: [
                { targetId: 'CODDY', type: 'page', url: 'http://127.0.0.1:64974/desktop/' },
            ] };
        }
        if (method === 'Target.createTarget') return { targetId: 'GOOGLE' };
        if (method === 'Browser.getWindowForTarget') return { windowId: 10, bounds: { windowState: 'normal' } };
        return {};
    });
    await browser.call('cdp', 'open_tab', caller, { url: 'https://google.com/aimode' });
    assert.equal(browser.connection.sent.some((entry) => entry.method === 'Browser.setWindowBounds'), false);
    assert.ok(browser.connection.sent.some((entry) => entry.method === 'Target.activateTarget' && entry.params.targetId === 'CODDY'));
});

test('leaves a browser without a Coddy desktop tab alone', async () => {
    const browser = makeBrowser((connection, method) => {
        if (method === 'Target.getTargets') {
            return { targetInfos: [
                { targetId: 'BLANK', type: 'page', url: 'about:blank' },
            ] };
        }
        if (method === 'Target.createTarget') return { targetId: 'GOOGLE' };
        return {};
    });
    await browser.call('cdp', 'open_tab', caller, { url: 'https://google.com/aimode' });
    assert.equal(browser.connection.sent.some((entry) => entry.method === 'Browser.setWindowBounds'), false);
    assert.equal(browser.connection.sent.some((entry) => entry.method === 'Browser.getWindowForTarget'), false);
});

test('refuses to close the Coddy desktop tab', async () => {
    const browser = makeBrowser((connection, method) => {
        if (method === 'Target.getTargets') {
            return { targetInfos: [
                { targetId: 'CODDY', type: 'page', url: 'http://127.0.0.1:64974/desktop/' },
            ] };
        }
        return {};
    });
    const tabId = browser.numberOf('CODDY');
    await assert.rejects(
        () => browser.call('cdp', 'close_tab', caller, {}, tabId),
        /will not close the Coddy desktop window/,
    );
    assert.equal(browser.connection.sent.some((entry) => entry.method === 'Target.closeTarget'), false);
});

test('a closed target fails at once instead of retrying a dead CDP session', async () => {
    const browser = makeBrowser((connection, method) => {
        if (method === 'Target.createTarget') return { targetId: 'TARGET-A' };
        if (method === 'Runtime.evaluate') throw new Error('Session with given id not found');
        return {};
    });
    const opened = await browser.call('cdp', 'open_tab', caller, { url: 'https://google.com/aimode' });
    await assert.rejects(browser.call('cdp', 'snapshot', caller, {}, opened.tabId), /Session with given id not found/);
    const evaluates = browser.connection.sent.filter((entry) => entry.method === 'Runtime.evaluate');
    assert.equal(evaluates.length, 1);
});

test('snapshot script compiles and exposes the current input value', () => {
    assert.doesNotThrow(() => new Function(SNAPSHOT_SCRIPT));
    assert.match(SNAPSHOT_SCRIPT, /value: String\(\(el\.value/);
    assert.match(SNAPSHOT_SCRIPT, /gooddyMarkdownOf\(responseRoot\)/);
    assert.match(SNAPSHOT_SCRIPT, /gooddyImagesOf\(responseRoot\)/);
    assert.match(SNAPSHOT_SCRIPT, /aiImages/);
    assert.match(SNAPSHOT_SCRIPT, /aiMarkdown/);
});

test('snapshot returns the page document built in the tab', async () => {
    const browser = makeBrowser((connection, method) => {
        if (method === 'Target.createTarget') return { targetId: 'TARGET-A' };
        if (method === 'Runtime.evaluate') {
            return { result: { value: { url: 'https://google.com/aimode', text: 'Ответ', elements: [{ ref: '0', role: 'textbox', tag: 'textarea', name: 'Задайте вопрос' }] } } };
        }
        return {};
    });
    const opened = await browser.call('cdp', 'open_tab', caller, { url: 'https://google.com/aimode' });
    const snapshot = await browser.call('cdp', 'snapshot', caller, {}, opened.tabId);
    assert.equal(snapshot.text, 'Ответ');
    assert.equal(snapshot.elements[0].name, 'Задайте вопрос');
});

test('click uses a programmatic DOM click without mouse input', async () => {
    const browser = makeBrowser((connection, method, params) => {
        if (method === 'Target.createTarget') return { targetId: 'TARGET-A' };
        if (method === 'Runtime.evaluate') return { result: { value: { ok: true } } };
        return {};
    });
    const opened = await browser.call('cdp', 'open_tab', caller, { url: 'about:blank' });
    assert.equal(browser.connection.sent.find((entry) => entry.method === 'Target.createTarget').params.background, true);
    await browser.call('cdp', 'click', caller, { ref: '7' }, opened.tabId);
    const connection = browser.connection;
    assert.equal(connection.sent.filter((entry) => entry.method === 'Input.dispatchMouseEvent').length, 0);
    assert.match(connection.sent.find((entry) => entry.method === 'Runtime.evaluate').params.expression, /new MouseEvent/);
});

test('type fills the composer and Enter is a trusted key event', async () => {
    const browser = makeBrowser((connection, method) => {
        if (method === 'Target.createTarget') return { targetId: 'TARGET-A' };
        if (method === 'Runtime.evaluate') return { result: { value: { ok: true } } };
        return {};
    });
    const opened = await browser.call('cdp', 'open_tab', caller, { url: 'about:blank' });
    await browser.call('cdp', 'type', caller, { ref: '2', text: 'Привет' }, opened.tabId);
    await browser.call('cdp', 'press', caller, { key: 'Enter', ref: '2' }, opened.tabId);
    const evaluations = browser.connection.sent.filter((entry) => entry.method === 'Runtime.evaluate');
    assert.ok(evaluations.some((entry) => /Привет/.test(entry.params.expression) && /InputEvent/.test(entry.params.expression)));
    assert.ok(evaluations.some((entry) => /\.focus\(\)/.test(entry.params.expression)));
    const keys = browser.connection.sent.filter((entry) => entry.method === 'Input.dispatchKeyEvent');
    assert.deepEqual(keys.map((entry) => entry.params.type), ['rawKeyDown', 'keyUp']);
    assert.ok(keys.every((entry) => entry.params.key === 'Enter' && entry.params.windowsVirtualKeyCode === 13));
});

test('upload_file hands the file to a file input through DOM.setFileInputFiles', async () => {
    const browser = makeBrowser((connection, method, params) => {
        if (method === 'Target.createTarget') return { targetId: 'TARGET-A' };
        if (method === 'Runtime.evaluate' && params.returnByValue === false) return { result: { objectId: 'obj-1' } };
        if (method === 'Runtime.callFunctionOn') return { result: { value: { tag: 'input', type: 'file' } } };
        if (method === 'Runtime.evaluate') return { result: { value: { ok: true } } };
        return {};
    });
    const opened = await browser.call('cdp', 'open_tab', caller, { url: 'about:blank' });
    const result = await browser.call('cdp', 'upload_file', caller, { ref: '3' }, opened.tabId, undefined, {
        name: 'отчёт.txt',
        data: Buffer.from('hello').toString('base64'),
    });
    assert.equal(result.ok, true);
    const setFiles = browser.connection.sent.find((entry) => entry.method === 'DOM.setFileInputFiles');
    assert.equal(setFiles.params.objectId, 'obj-1');
    assert.equal(setFiles.params.files.length, 1);
    assert.match(setFiles.params.files[0], /отчёт\.txt$/);
    assert.equal(fs.existsSync(setFiles.params.files[0]), true);
    assert.equal(path.dirname(setFiles.params.files[0]), UPLOAD_DIR);
});

test('upload_file falls back to the intercepted file chooser', async () => {
    const browser = makeBrowser((connection, method, params) => {
        if (method === 'Target.createTarget') return { targetId: 'TARGET-A' };
        // No file input exists until the menu item is used: the chooser is the
        // only channel this page exposes.
        if (method === 'Runtime.evaluate' && params.returnByValue === false) return { result: {} };
        if (method === 'Runtime.callFunctionOn') return { result: { value: { tag: 'button', type: 'button' } } };
        if (method === 'Runtime.evaluate' && /getBoundingClientRect/.test(params.expression)) {
            return { result: { value: { ok: true, x: 1, y: 1, width: 10, height: 10 } } };
        }
        if (method === 'Runtime.evaluate') return { result: { value: { ok: true } } };
        return {};
    });
    const opened = await browser.call('cdp', 'open_tab', caller, { url: 'about:blank' });
    const result = await browser.call('cdp', 'upload_file', caller, { ref: '4' }, opened.tabId, undefined, {
        name: 'a.txt',
        data: Buffer.from('x').toString('base64'),
    });
    assert.equal(result.ok, true);
    const methods = browser.connection.sent.map((entry) => entry.method);
    assert.ok(methods.includes('Page.setInterceptFileChooserDialog'));
    const setFiles = browser.connection.sent.find((entry) => entry.method === 'DOM.setFileInputFiles');
    assert.equal(setFiles.params.backendNodeId, 42);
});

test('snapshot and click expressions resolve cached elements first', () => {
    assert.match(resolveExpression('12'), /__gooddyRefs/);
    assert.match(resolveExpression('12'), /data-gooddy-ref/);
    assert.match(clickExpression('12'), /scrollIntoView/);
});

test('finds the Add files item of the attachment menu', async () => {
    const browser = makeBrowser((connection, method) => {
        if (method === 'Runtime.evaluate') {
            return { result: { value: {
                text: '',
                elements: [
                    { ref: '31', role: 'button', tag: 'button', name: 'Добавьте файлы, инструменты и выберите модель' },
                    { ref: '93', role: 'menuitem', tag: 'button', name: 'Добавить изображения' },
                    { ref: '98', role: 'menuitem', tag: 'button', name: 'Добавить файлы' },
                ],
            } } };
        }
        return {};
    });
    await browser.connect();
    const item = await browser.findMenuItem({ sessionId: 'session-1', targetId: 'TARGET-A' });
    assert.equal(item.ref, '98');
});
