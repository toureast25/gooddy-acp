const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { GoogleAiMode, extractLatestResponse, latestAnswer, answerImagesOf, stableMarkdownPrefix, findInput, findSendButton, findAddFilesButton, findSignInButton, requiresSignIn, isAiModeUrl, warnDegradedExtraction, resetDegradedExtractionWarnings } = require('../src/google-ai-mode');
const { saveDialogue, loadDialogue } = require('../src/sessions');

const inputPage = 'Задайте вопрос';
const answerPage = [
    'Режим ИИ',
    'Чат в режиме ИИ: Тест',
    'Тест',
    'Ответ в режиме ИИ, исходный запрос: "Тест"',
    'Связь работает, я на связи.',
    'ИИ может ошибаться. Проверяйте его ответы.',
    'Ответ от режима ИИ готов.',
].join('\n');

test('rejects an oversized textarea value before opening or inspecting a tab', async () => {
    let calls = 0;
    const browser = {
        async list() { calls++; return []; },
        async call() { calls++; throw new Error('unexpected browser call'); },
    };
    const aiMode = new GoogleAiMode(browser, { googlePromptMaxChars: 4, googleUrl: 'https://google.com/aimode' });
    await assert.rejects(aiMode.prompt({ id: 'too-long' }, '12345'), /4-character limit/);
    assert.equal(calls, 0);
});

test('recognises an explicit Google sign-in control without matching answer text', () => {
    const signedOut = { text: 'Войти в Google', elements: [
        { ref: 'login', tag: 'button', role: 'button', name: 'Войти' },
    ] };
    const signedInHistory = { text: 'Ответ в режиме ИИ\nЧтобы войти в аккаунт, нажмите Войти.\nAI can make mistakes.', elements: [] };
    assert.equal(findSignInButton(signedOut).ref, 'login');
    assert.equal(requiresSignIn(signedOut), true);
    assert.equal(requiresSignIn(signedInHistory), false);
});

test('a signed-out page opens a visible sign-in window and continues after sign-in', async () => {
    const actions = [];
    let submitted = false;
    let signedIn = false;
    const browser = {
        async list() { return [{ id: 'chrome', tabs: [{ id: 1, url: 'https://www.google.com/aimode' }] }]; },
        async call(browserId, action, caller, params, tabId) {
            actions.push({ action, tabId, params });
            if (action === 'ping') return { ok: true };
            if (action === 'open_tab') {
                assert.equal(params.foreground, true);
                assert.match(params.url, /^https:\/\/accounts\.google\.com\/ServiceLogin\?continue=/);
                signedIn = true;
                return { tabId: 5 };
            }
            if (action === 'snapshot') {
                if (!signedIn) return { url: 'https://www.google.com/aimode', text: 'Войти в Google', elements: [
                    { ref: 'login', tag: 'button', role: 'button', name: 'Войти' },
                ] };
                if (!submitted) return { url: 'https://www.google.com/aimode', text: inputPage, elements: [
                    { ref: 'ask', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос' },
                    { ref: 'send', tag: 'button', role: 'button', name: 'Отправить' },
                ] };
                return { url: 'https://www.google.com/aimode', text: answerPage, elements: [] };
            }
            if (action === 'type') return { ok: true };
            if (action === 'click' || action === 'press') { submitted = true; return { ok: true }; }
            throw new Error('Unexpected action ' + action);
        },
    };
    const aiMode = new GoogleAiMode(browser, { node: 'test', googleUrl: 'https://google.com/aimode', timeoutMs: 2000, pollIntervalMs: 1, signInTimeoutMs: 5000 });
    const session = { id: 'sign-in', tabId: 1, browserId: 'chrome' };
    assert.equal(await aiMode.prompt(session, 'привет'), 'Связь работает, я на связи.');
    assert.equal(session.tabId, 5);
    assert.ok(actions.some((entry) => entry.action === 'open_tab' && entry.params.foreground === true));
});

test('a blank first snapshot still opens the sign-in window once the page loads', async () => {
    let snapshots = 0;
    let opened = false;
    let submitted = false;
    const browser = {
        async list() { return [{ id: 'chrome', tabs: [{ id: 1, url: 'https://www.google.com/aimode?q=late-sign-in' }] }]; },
        async call(browserId, action, caller, params) {
            if (action === 'ping') return { ok: true };
            if (action === 'open_tab') {
                assert.equal(params.foreground, true);
                opened = true;
                return { tabId: 5 };
            }
            if (action === 'snapshot') {
                if (opened) {
                    if (!submitted) return { url: 'https://www.google.com/aimode?q=late-sign-in', text: inputPage, elements: [
                        { ref: 'ask', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос' },
                        { ref: 'send', tag: 'button', role: 'button', name: 'Отправить' },
                    ] };
                    return { url: 'https://www.google.com/aimode?q=late-sign-in', text: answerPage, elements: [] };
                }
                snapshots++;
                if (snapshots <= 2) return { url: 'about:blank', text: '', elements: [] };
                return { url: 'https://www.google.com/aimode?q=late-sign-in', text: 'Войти в Google', elements: [
                    { ref: 'login', tag: 'button', role: 'button', name: 'Войти' },
                ] };
            }
            if (action === 'type') return { ok: true };
            if (action === 'click' || action === 'press') { submitted = true; return { ok: true }; }
            throw new Error('Unexpected action ' + action);
        },
    };
    const aiMode = new GoogleAiMode(browser, { node: 'test', googleUrl: 'https://google.com/aimode', timeoutMs: 2000, pollIntervalMs: 1, signInTimeoutMs: 5000 });
    const session = { id: 'late-sign-in', tabId: 1, browserId: 'chrome' };
    assert.equal(await aiMode.prompt(session, 'привет'), 'Связь работает, я на связи.');
    assert.equal(session.tabId, 5);
});

test('a sign-in that never completes fails with a clear message', async () => {
    let opened = false;
    const browser = {
        async list() { return [{ id: 'chrome', tabs: [{ id: 1, url: 'https://www.google.com/aimode' }] }]; },
        async call(browserId, action) {
            if (action === 'ping') return { ok: true };
            if (action === 'open_tab') { opened = true; return { tabId: 5 }; }
            if (action === 'snapshot') {
                if (!opened) return { url: 'https://www.google.com/aimode', text: 'Войти в Google', elements: [
                    { ref: 'login', tag: 'button', role: 'button', name: 'Войти' },
                ] };
                return { url: 'https://accounts.google.com/ServiceLogin', text: 'Sign in', elements: [] };
            }
            throw new Error('Unexpected action ' + action);
        },
    };
    const aiMode = new GoogleAiMode(browser, { googleUrl: 'https://google.com/aimode', signInTimeoutMs: 30, pollIntervalMs: 10 });
    await assert.rejects(aiMode.prompt({ id: 'no-sign-in', tabId: 1, browserId: 'chrome' }, 'Test'), /did not finish within/);
});

test('a sign-out during generation rejects instead of waiting for the response timeout', async () => {
    let submitted = false;
    const browser = {
        async list() { return [{ id: 'chrome', tabs: [{ id: 1, url: 'https://www.google.com/aimode' }] }]; },
        async call(browserId, action) {
            if (action === 'ping') return { ok: true };
            if (action === 'open_tab') return { tabId: 5 };
            if (action === 'type') return { ok: true };
            if (action === 'click' || action === 'press') { submitted = true; return { ok: true }; }
            if (action === 'snapshot') {
                if (submitted) return { text: 'Вы не вошли в аккаунт.', elements: [
                    { ref: 'login', tag: 'button', role: 'button', name: 'Войти' },
                ] };
                return { text: inputPage, elements: [
                    { ref: 'ask', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос' },
                    { ref: 'send', tag: 'button', role: 'button', name: 'Отправить' },
                ] };
            }
            throw new Error('Unexpected action ' + action);
        },
    };
    const aiMode = new GoogleAiMode(browser, { googleUrl: 'https://google.com/aimode', timeoutMs: 2000, pollIntervalMs: 10, signInTimeoutMs: 20 });
    await assert.rejects(aiMode.prompt({ id: 'signed-out-midstream', tabId: 1, browserId: 'chrome' }, 'Test'), /did not finish within/);
});

test('extracts only the latest AI Mode answer', () => {
    const text = answerPage + '\n' + [
        'Перейти к предыдущему запросу',
        'Ответ в режиме ИИ, исходный запрос: "follow-up"',
        'Новый ответ.',
        'ИИ может ошибаться. Проверяйте его ответы.',
    ].join('\n');
    assert.equal(extractLatestResponse(text), 'Новый ответ.');
    assert.equal(extractLatestResponse('AI Mode response, original query: "Hi"\nHello.\nAI can make mistakes.'), 'Hello.');
});

test('prefers the serialized answer markdown and keeps a plain-text mode', () => {
    const snapshot = {
        aiMarkdown: '### Ответ в режиме ИИ, исходный запрос: "Hi"\n\n## Плюсы\n\n- **быстро**\n- удобно',
        text: 'Ответ в режиме ИИ, исходный запрос: "Hi"\nПлюсы\nбыстро\nудобно',
        aiResponse: 'Плюсы',
    };
    assert.equal(latestAnswer(snapshot), '## Плюсы\n\n- **быстро**\n- удобно');
    assert.equal(latestAnswer(snapshot, '', 'text'), 'Плюсы\nбыстро\nудобно');
});

test('keeps the serialized answer when Google renders the heading outside the block', () => {
    const snapshot = {
        aiMarkdown: '### Что такое REST API\n\nЭто архитектурный стиль.\n\n- **HTTP**\n- JSON',
        text: 'Ответ в режиме ИИ, исходный запрос: "REST"\nЧто такое REST API\nЭто архитектурный стиль.\nHTTP\nJSON',
    };
    assert.equal(latestAnswer(snapshot), snapshot.aiMarkdown);
});

test('ignores a serialized root that spans several answers', () => {
    const snapshot = {
        aiMarkdown: 'Ответ в режиме ИИ, исходный запрос: "one"\nПервый.\n\nОтвет в режиме ИИ, исходный запрос: "two"\nВторой.',
        text: 'Ответ в режиме ИИ, исходный запрос: "one"\nПервый.\n\nОтвет в режиме ИИ, исходный запрос: "two"\nВторой.',
    };
    assert.equal(latestAnswer(snapshot), 'Второй.');
});

test('a heading Google wrote before the body is not treated as the answer', () => {
    const heading = '### Ответ в режиме ИИ, исходный запрос: "то есть красную"';
    const body = 'Вот сгенерированное изображение.\n\nХотите изменить **форму игрушки**?';
    assert.equal(latestAnswer({ aiMarkdown: heading, text: heading + '\n' + body }), body);
    assert.equal(latestAnswer({ aiMarkdown: heading, text: heading }), '');
    assert.equal(latestAnswer({ aiMarkdown: heading, text: heading, aiResponse: 'Вот сгенерированное изображение.' }), 'Вот сгенерированное изображение.');
});

test('pictures of the answer are validated, deduplicated and capped', () => {
    const png = Buffer.from('png').toString('base64');
    const jpeg = Buffer.from('jpeg').toString('base64');
    const images = answerImagesOf({ aiImages: [
        { mimeType: 'image/png', data: png, alt: 'one' },
        { mimeType: 'image/png', data: png, alt: 'duplicate' },
        { mimeType: 'image/svg+xml', data: jpeg },
        { mimeType: 'image/jpeg', data: 'not base64!' },
        { mimeType: 'image/jpg', data: jpeg },
    ] });
    assert.equal(images.length, 1);
    assert.equal(images[0].mimeType, 'image/png');
    assert.equal(images[0].alt, 'one');
    assert.deepEqual(answerImagesOf({ aiImages: [{ mimeType: 'image/png', data: png }, { mimeType: 'image/jpeg', data: jpeg }] }, 1).length, 1);
    assert.deepEqual(answerImagesOf({}), []);
    assert.deepEqual(answerImagesOf(null), []);
});

test('streams only whole blocks while the answer is still being written', () => {
    assert.equal(stableMarkdownPrefix('one\n\ntwo\n\nthr'), 'one\n\ntwo\n\n');
    assert.equal(stableMarkdownPrefix('```js\nconst a = 1;\n\nconst b = 2;\n```\n\ntail'), '```js\nconst a = 1;\n\nconst b = 2;\n```\n\n');
    assert.equal(stableMarkdownPrefix('only one block'), '');
    assert.equal(stableMarkdownPrefix(''), '');
});

test('finds accessible input and send controls', () => {
    const snapshot = { elements: [
        { ref: 'input', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос' },
        { ref: 'send', tag: 'button', role: 'button', name: 'Отправить' },
    ] };
    assert.equal(findInput(snapshot).ref, 'input');
    assert.equal(findSendButton(snapshot).ref, 'send');
    assert.equal(isAiModeUrl('https://www.google.com/search?udm=50&q=test'), true);
    assert.equal(isAiModeUrl('https://example.com/'), false);
});

test('send control selection ignores disabled duplicates and prefers the visible button', () => {
    const snapshot = { elements: [
        { ref: 'hidden', tag: 'button', role: 'button', name: 'Отправить', disabled: true, width: 0, height: 0 },
        { ref: 'small', tag: 'button', role: 'button', name: 'Отправить', width: 20, height: 20 },
        { ref: 'visible', tag: 'button', role: 'button', name: 'Отправить', width: 40, height: 40 },
    ] };
    assert.equal(findSendButton(snapshot).ref, 'visible');
    assert.equal(findSendButton({ elements: [snapshot.elements[0]] }), null);
});

test('prefers the visible AI Mode textbox over a hidden duplicate', () => {
    const snapshot = { elements: [
        { ref: 'hidden', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос', width: 0, height: 0 },
        { ref: 'real', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос', width: 900, height: 64 },
        { ref: 'header', tag: 'input', role: 'searchbox', name: 'Поиск', width: 400, height: 40 },
        { ref: 'file', tag: 'input', type: 'file', role: 'file', name: '', width: 0, height: 0 },
    ] };
    assert.equal(findInput(snapshot).ref, 'real');
});

test('recognises the attachment menu opener and its items', () => {
    assert.equal(findAddFilesButton({ elements: [
        { ref: '31', tag: 'button', role: 'button', name: 'Добавьте файлы, инструменты и выберите модель' },
    ] }).ref, '31');
    assert.equal(findAddFilesButton({ elements: [
        { ref: '98', tag: 'button', role: 'menuitem', name: 'Добавить файлы' },
    ] }).ref, '98');
    assert.equal(findAddFilesButton({ elements: [
        { ref: '32', tag: 'button', role: 'button', name: 'Микрофон' },
    ] }), null);
});

test('each ACP session opens a separate AI Mode dialogue', async () => {
    let nextTabId = 10;
    const opened = [];
    const browser = {
        async list() {
            return [{ id: 'chrome-home', tabs: [{ id: 4, yours: false, url: 'https://www.google.com/search?udm=50' }] }];
        },
        async call(browserId, action) {
            if (action === 'open_tab') {
                const tabId = nextTabId++;
                opened.push(tabId);
                return { tabId };
            }
            throw new Error('Unexpected action ' + action);
        },
    };
    const aiMode = new GoogleAiMode(browser, { node: 'gooddy-acp', browserId: '', googleUrl: 'https://google.com/aimode' });
    const first = { id: 'gooddy_first' };
    const second = { id: 'gooddy_second' };
    await aiMode.ensureTab(first);
    await aiMode.ensureTab(second);
    assert.equal(first.tabId, 10);
    assert.equal(second.tabId, 11);
    assert.deepEqual(opened, [10, 11]);
});

test('rejects a regular search AI Overview before sending a prompt', async () => {
    const browser = {
        async list() { return [{ id: 'chrome', tabs: [{ id: 1, url: 'https://www.google.com/search?udm=50&q=test' }] }]; },
        async call(browserId, action) {
            if (action === 'ping') return { ok: true };
            assert.equal(action, 'snapshot');
            return { url: 'https://www.google.com/search?udm=50&q=test', text: 'Режим ИИ\nВсе\nОбзор от ИИ\nЗадайте вопрос', aiResponse: '', elements: [
                { ref: 'ask', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос' },
            ] };
        },
    };
    const aiMode = new GoogleAiMode(browser, { node: 'test', googleUrl: 'https://google.com/aimode' });
    await assert.rejects(aiMode.prompt({ id: 'overview', tabId: 1, browserId: 'chrome' }, 'Test'), /regular search AI Overview/);
});

test('structured CDP answers never include a newly submitted user query', async (t) => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-structured-answer-test-'));
    t.after(() => fs.rmSync(home, { recursive: true, force: true }));
    let submitted = false;
    const browser = {
        async list() { return [{ id: 'chrome-home', tabs: [] }]; },
        async call(browserId, action) {
            if (action === 'open_tab') return { tabId: 5 };
            if (action === 'type') return { ok: true };
            if (action === 'click' || action === 'press') { submitted = true; return { ok: true }; }
            if (action === 'snapshot') {
                if (!submitted) return { text: inputPage, aiResponse: '', responseComplete: false, elements: [
                    { ref: 'ask', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос' },
                    { ref: 'send', tag: 'button', role: 'button', name: 'Отправить' },
                ] };
                return { text: inputPage + '\nНовый вопрос\nОтвет в режиме ИИ, исходный запрос: "Новый вопрос"', aiResponse: 'ТОЛЬКО_ОТВЕТ', responseComplete: true, elements: [] };
            }
            throw new Error('Unexpected action ' + action);
        },
    };
    const aiMode = new GoogleAiMode(browser, { home, node: 'test', browserId: '', googleUrl: 'https://google.com/aimode', timeoutMs: 2000, pollIntervalMs: 1 });
    const session = { id: 'structured' };
    assert.equal(await aiMode.prompt(session, 'Новый вопрос'), 'ТОЛЬКО_ОТВЕТ');
});

test('falls back to page text when the structured answer payload is empty', async () => {
    let submitted = false;
    const browser = {
        async list() { return [{ id: 'chrome-home', tabs: [] }]; },
        async call(browserId, action) {
            if (action === 'open_tab') return { tabId: 5 };
            if (action === 'type') return { ok: true };
            if (action === 'click' || action === 'press') { submitted = true; return { ok: true }; }
            if (action === 'snapshot') {
                if (!submitted) return { text: inputPage, aiResponse: '', responseComplete: false, elements: [
                    { ref: 'ask', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос' },
                    { ref: 'send', tag: 'button', role: 'button', name: 'Отправить' },
                ] };
                return { text: answerPage, aiResponse: '', responseComplete: true, elements: [] };
            }
            throw new Error('Unexpected action ' + action);
        },
    };
    const aiMode = new GoogleAiMode(browser, { node: 'test', browserId: '', googleUrl: 'https://google.com/aimode', timeoutMs: 2000, pollIntervalMs: 1 });
    assert.equal(await aiMode.prompt({ id: 'text-fallback' }, 'Тест'), 'Связь работает, я на связи.');
});

test('a reopened dialogue uses Google history as baseline and streams only the new answer', async (t) => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-history-test-'));
    t.after(() => fs.rmSync(home, { recursive: true, force: true }));
    const url = 'https://www.google.com/aimode?q=restored';
    saveDialogue(home, 'history', url, 'History');
    let submitted = false;
    const historyPage = answerPage.replace('Связь работает, я на связи.', 'Предыдущий ответ из истории Google.');
    const browser = {
        async list() { return [{ id: 'chrome-home', tabs: [] }]; },
        async call(browserId, action, caller, params, tabId) {
            if (action === 'open_tab') {
                assert.equal(params.url, url);
                return { tabId: 8 };
            }
            if (action === 'type') return { ok: true };
            if (action === 'click' || action === 'press') { submitted = true; return { ok: true }; }
            if (action === 'snapshot') {
                if (!submitted) return { url, text: historyPage, elements: [
                    { ref: 'ask', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос' },
                    { ref: 'send', tag: 'button', role: 'button', name: 'Отправить' },
                ] };
                return { url, text: answerPage, elements: [] };
            }
            throw new Error('Unexpected action ' + action);
        },
    };
    const aiMode = new GoogleAiMode(browser, { home, node: 'test', browserId: '', googleUrl: 'https://google.com/aimode', timeoutMs: 2000, pollIntervalMs: 1 });
    const session = { id: 'history' };
    let streamed = '';
    assert.equal(await aiMode.prompt(session, 'Новый вопрос', (value) => { streamed += value; }), 'Связь работает, я на связи.');
    assert.equal(streamed, 'Связь работает, я на связи.');
    assert.equal(loadDialogue(home, 'history').url, url);
});

test('a reopened dialogue without visible Google history rejects before sending', async (t) => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-missing-history-test-'));
    t.after(() => fs.rmSync(home, { recursive: true, force: true }));
    const url = 'https://www.google.com/aimode?q=missing-history';
    saveDialogue(home, 'missing', url);
    const actions = [];
    const browser = {
        async list() { return [{ id: 'chrome-home', tabs: [] }]; },
        async call(browserId, action) {
            actions.push(action);
            if (action === 'open_tab') return { tabId: 9 };
            if (action === 'snapshot') return { url, text: inputPage, elements: [
                { ref: 'ask', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос' },
            ] };
            throw new Error('Unexpected action ' + action);
        },
    };
    const aiMode = new GoogleAiMode(browser, { home, node: 'test', browserId: '', googleUrl: 'https://google.com/aimode', pollIntervalMs: 50 });
    await assert.rejects(aiMode.prompt({ id: 'missing' }, 'Continue'), /did not restore the previous AI Mode answer/);
    assert.equal(actions[0], 'open_tab');
    // list_tabs only waits for the tab to leave about:blank; nothing is sent.
    assert.ok(actions.slice(1).every((action) => action === 'snapshot' || action === 'list_tabs'));
});

test('a tab closed by the user is reopened from the saved dialogue and continues', async (t) => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-closed-tab-test-'));
    t.after(() => fs.rmSync(home, { recursive: true, force: true }));
    const url = 'https://www.google.com/search?udm=50&q=restored';
    saveDialogue(home, 'closed-tab', url, 'Closed');
    const historyPage = answerPage.replace('Связь работает, я на связи.', 'Старый ответ.');
    let submitted = false;
    const actions = [];
    const browser = {
        async list() { return [{ id: 'chrome-home', tabs: [{ id: 3, url }, { id: 7, url: 'https://www.google.com/aimode' }] }]; },
        async call(browserId, action, caller, params) {
            actions.push(action);
            if (action === 'ping') throw new Error('Session with given id not found');
            if (action === 'open_tab') {
                assert.equal(params.url, url);
                return { tabId: 12 };
            }
            if (action === 'type') return { ok: true };
            if (action === 'click' || action === 'press') { submitted = true; return { ok: true }; }
            if (action === 'snapshot') {
                if (!submitted) return { url, text: historyPage, elements: [
                    { ref: 'ask', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос' },
                    { ref: 'send', tag: 'button', role: 'button', name: 'Отправить' },
                ] };
                return { url, text: answerPage, elements: [] };
            }
            throw new Error('Unexpected action ' + action);
        },
    };
    const aiMode = new GoogleAiMode(browser, { home, node: 'test', browserId: '', googleUrl: 'https://google.com/aimode', timeoutMs: 2000, pollIntervalMs: 1 });
    const session = { id: 'closed-tab', tabId: 3, savedUrl: url, dialogueUrl: url };
    assert.equal(await aiMode.prompt(session, 'Продолжим'), 'Связь работает, я на связи.');
    assert.equal(actions[0], 'ping');
    assert.ok(actions.includes('open_tab'));
    assert.equal(session.tabId, 12);
});

test('rotates to a new tab and restores the old dialogue if seeding fails', async () => {
    const actions = [];
    const browser = {
        async list() { return [{ id: 'chrome-home', tabs: [] }]; },
        async call(browserId, action, caller, params, tabId) {
            actions.push({ action, tabId });
            if (action === 'open_tab') return { tabId: 2 };
            // A freshly opened tab reports its URL at once, so the navigation
            // wait costs one poll and the seeding failure stays the outcome.
            if (action === 'list_tabs') return { tabs: [{ id: 2, url: 'https://www.google.com/aimode?q=seed' }] };
            return { ok: true };
        },
    };
    const aiMode = new GoogleAiMode(browser, { node: 'gooddy-acp', browserId: '', googleUrl: 'https://google.com/aimode' });
    const session = { id: 'gooddy_rotate', browserId: 'chrome-home', tabId: 1, savedUrl: 'https://google.com/aimode?q=old', dialogueUrl: 'https://google.com/aimode?q=old' };
    aiMode.prompt = async (current, seed) => {
        assert.equal(current.tabId, 2);
        assert.match(seed, /Compacted context/);
        current.savedUrl = 'https://google.com/aimode?q=uncommitted';
        throw new Error('seed failed');
    };
    await assert.rejects(aiMode.rotate(session, '## Compacted context\nsummary'), /seed failed/);
    assert.equal(session.tabId, 1);
    assert.equal(session.savedUrl, 'https://google.com/aimode?q=old');
    assert.equal(session.dialogueUrl, 'https://google.com/aimode?q=old');
    assert.deepEqual(actions, [
        { action: 'open_tab', tabId: undefined },
        { action: 'list_tabs', tabId: undefined },
        { action: 'close_tab', tabId: 2 },
    ]);
});

test('returns the whole page answer when the structured aiResponse holds only the first fragment', async () => {
    const multiParagraphPage = [
        'Режим ИИ',
        'Чат в режиме ИИ: Привет',
        'Привет',
        'Ответ в режиме ИИ, исходные файлы: tools.json, исходный запрос: "Привет"',
        'Привет! (вижу, что «ghbdtn» набрано в английской раскладке 🙂)',
        'Чем я могу вам помочь?',
        'Расскажите, какую задачу нужно решить.',
        'Перейти к предыдущему запросу',
        'Ответ от режима ИИ готов.',
    ].join('\n');
    let submitted = false;
    const browser = {
        async list() { return [{ id: 'chrome-home', tabs: [] }]; },
        async call(browserId, action) {
            if (action === 'open_tab') return { tabId: 5 };
            if (action === 'type') return { ok: true };
            if (action === 'click' || action === 'press') { submitted = true; return { ok: true }; }
            if (action === 'snapshot') {
                if (!submitted) return { text: inputPage, aiResponse: '', responseComplete: false, elements: [
                    { ref: 'ask', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос' },
                    { ref: 'send', tag: 'button', role: 'button', name: 'Отправить' },
                ] };
                return { text: multiParagraphPage, aiResponse: 'Привет!', responseComplete: true, elements: [] };
            }
            throw new Error('Unexpected action ' + action);
        },
    };
    const aiMode = new GoogleAiMode(browser, { node: 'test', browserId: '', googleUrl: 'https://google.com/aimode', timeoutMs: 2000, pollIntervalMs: 1 });
    assert.equal(
        await aiMode.prompt({ id: 'multi-paragraph' }, 'Привет'),
        'Привет! (вижу, что «ghbdtn» набрано в английской раскладке 🙂)\nЧем я могу вам помочь?\nРасскажите, какую задачу нужно решить.',
    );
});

test('submits a prompt and streams the answer through Coddy Browser calls', async () => {
    const calls = [];
    let submitted = false;
    let polls = 0;
    const browser = {
        async list() {
            return [{ id: 'chrome-home', name: 'Chrome', tabs: [] }];
        },
        async call(browserId, action, caller, params, tabId) {
            calls.push({ browserId, action, caller, params, tabId });
            if (action === 'open_tab') return { tabId: 7 };
            if (action === 'type') return { ok: true };
            if (action === 'press') {
                submitted = true;
                return { ok: true };
            }
            if (action === 'click') {
                submitted = true;
                return { ok: true };
            }
            if (action === 'snapshot') {
                if (!submitted) {
                    return { text: inputPage, elements: [
                        { ref: 'ask', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос' },
                        ...(calls.some((call) => call.action === 'type') ? [{ ref: 'send', tag: 'button', role: 'button', name: 'Отправить' }] : []),
                    ] };
                }
                polls++;
                if (polls === 1) return { text: answerPage.replace('Связь работает, я на связи.', 'Связь'), elements: [] };
                return { text: answerPage, elements: [] };
            }
            throw new Error('Unexpected action ' + action);
        },
    };
    const config = { node: 'gooddy-acp', browserId: '', googleUrl: 'https://google.com/aimode', timeoutMs: 2000, pollIntervalMs: 1, responseHeading: '' };
    const aiMode = new GoogleAiMode(browser, config);
    const session = { id: 'gooddy_test', title: 'Test' };
    let streamed = '';
    const answer = await aiMode.prompt(session, 'Тест', (chunk) => { streamed += chunk; });
    assert.equal(answer, 'Связь работает, я на связи.');
    assert.equal(streamed, answer);
    assert.equal(session.tabId, 7);
    assert.equal(calls.find((call) => call.action === 'type').params.text, 'Тест');
    assert.equal(calls.find((call) => call.action === 'click').params.ref, 'send');
    assert.match(calls.find((call) => call.action === 'open_tab').params.url, /aimode/);
});

test('retries a fresh send control when the first submission leaves the query in the input', async () => {
    const calls = [];
    let clicks = 0;
    let submitted = false;
    const browser = {
        async list() { return [{ id: 'chrome-home', tabs: [] }]; },
        async call(browserId, action, caller, params, tabId) {
            calls.push({ action, params });
            if (action === 'open_tab') return { tabId: 7 };
            if (action === 'type') return { ok: true };
            if (action === 'press') return { ok: true };
            if (action === 'click') {
                clicks++;
                if (clicks === 2) submitted = true;
                return { ok: true };
            }
            if (action === 'snapshot') {
                if (!submitted) return { text: inputPage, elements: [
                    { ref: 'ask', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос', value: 'Тест' },
                    { ref: 'hidden', tag: 'button', role: 'button', name: 'Отправить', disabled: true, width: 0, height: 0 },
                    { ref: 'stop', tag: 'button', role: 'button', name: 'Остановить', width: 0, height: 0 },
                    { ref: 'send', tag: 'button', role: 'button', name: 'Отправить', width: 40, height: 40 },
                ] };
                return { text: answerPage, elements: [] };
            }
            throw new Error('Unexpected action ' + action);
        },
    };
    const aiMode = new GoogleAiMode(browser, { node: 'test', googleUrl: 'https://google.com/aimode', timeoutMs: 2000, pollIntervalMs: 1 });
    const answer = await aiMode.prompt({ id: 'retry-submit' }, 'Тест');
    assert.equal(answer, 'Связь работает, я на связи.');
    assert.equal(clicks, 2);
    assert.deepEqual(calls.filter((call) => call.action === 'click').map((call) => call.params.ref), ['send', 'send']);
});

test('a new tab is read only after it leaves about:blank', async () => {
    const polls = [];
    const browser = {
        async list() { return [{ id: 'cdp', tabs: [] }]; },
        async call(browserId, action) {
            if (action === 'open_tab') return { tabId: 7 };
            if (action === 'list_tabs') {
                polls.push(polls.length);
                return { tabs: [{ id: 7, url: polls.length < 3 ? 'about:blank' : 'https://www.google.com/aimode' }] };
            }
            throw new Error('Unexpected action ' + action);
        },
    };
    const aiMode = new GoogleAiMode(browser, { pollIntervalMs: 1, tabLoadTimeoutMs: 5000, googleUrl: 'https://www.google.com/aimode' });
    const session = { id: 'wait-navigation', browserId: '', tabId: 0 };
    assert.equal(await aiMode.openNewTab(session, undefined), 7);
    assert.equal(session.tabId, 7);
    assert.equal(polls.length, 3);
});

test('a tab that never leaves about:blank fails with a clear message', async () => {
    const browser = {
        async list() { return [{ id: 'cdp', tabs: [] }]; },
        async call(browserId, action) {
            if (action === 'open_tab') return { tabId: 9 };
            if (action === 'list_tabs') return { tabs: [{ id: 9, url: 'about:blank' }] };
            throw new Error('Unexpected action ' + action);
        },
    };
    const aiMode = new GoogleAiMode(browser, { pollIntervalMs: 1, tabLoadTimeoutMs: 60, googleUrl: 'https://www.google.com/aimode' });
    await assert.rejects(
        aiMode.openNewTab({ id: 'blank-tab', browserId: '', tabId: 0 }, undefined),
        /stayed on about:blank/,
    );
});

test('a browser without list_tabs does not block opening a tab', async () => {
    const browser = {
        async list() { return [{ id: 'cdp', tabs: [] }]; },
        async call(browserId, action) {
            if (action === 'open_tab') return { tabId: 4 };
            throw new Error('Unexpected action ' + action);
        },
    };
    const aiMode = new GoogleAiMode(browser, { pollIntervalMs: 1, tabLoadTimeoutMs: 5000, googleUrl: 'https://www.google.com/aimode' });
    const session = { id: 'no-list-tabs', browserId: '', tabId: 0 };
    assert.equal(await aiMode.openNewTab(session, undefined), 4);
});

test('a blank page is not reported as degraded extraction', () => {
    resetDegradedExtractionWarnings();
    const logged = [];
    const logger = { warn: (...args) => logged.push(args) };

    const blank = { url: 'about:blank', meta: { strategyUsed: 'text-fallback' } };
    assert.equal(warnDegradedExtraction({ id: 'blank-warning' }, blank, logger), false);

    // A page that is still thinking has no answer heading: text fallback is
    // the normal state there, not a degraded extraction.
    const thinking = { url: 'https://www.google.com/search?udm=50', text: 'Режим ИИ\nЧат в режиме ИИ', meta: { strategyUsed: 'text-fallback' } };
    assert.equal(warnDegradedExtraction({ id: 'thinking-warning' }, thinking, logger), false);
    assert.equal(logged.length, 0);

    const answered = {
        url: 'https://www.google.com/search?udm=50&q=test',
        text: 'Ответ в режиме ИИ, исходный запрос: "test"\nOK',
        meta: { strategyUsed: 'text-fallback' },
    };
    assert.equal(warnDegradedExtraction({ id: 'answered-warning' }, answered, logger), true);
    assert.equal(logged.length, 1);
    resetDegradedExtractionWarnings();
});
