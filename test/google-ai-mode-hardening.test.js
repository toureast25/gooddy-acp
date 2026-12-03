const test = require('node:test');
const assert = require('node:assert/strict');
const {
    GoogleAiMode,
    resetDegradedExtractionWarnings,
    snapshotDiagnostics,
    countVisibleButtons,
    countVisibleInputs,
} = require('../src/google-ai-mode');

const inputPage = 'Задайте вопрос';

test('warns once per session when extraction degrades from primary', async () => {
    resetDegradedExtractionWarnings();
    const warnings = [];
    const originalWarn = console.warn;
    console.warn = (...args) => warnings.push(args);
    try {
        const browser = {
            async call() {
                // A degraded page still shows its answer: the warning is about a
                // page that has a response and cannot be parsed structurally.
                return {
                    url: 'https://example/aimode',
                    text: 'Ответ в режиме ИИ, исходный запрос: "test"\nOK',
                    elements: [],
                    meta: { strategyUsed: 'semantic' },
                };
            },
        };
        const aiMode = new GoogleAiMode(browser, { googleUrl: 'https://google.com/aimode' });
        const session = { id: 'degraded-session', browserId: 'chrome', tabId: 1 };
        await aiMode.snapshot(session);
        await aiMode.snapshot(session);
        assert.equal(warnings.length, 1);
        assert.match(String(warnings[0][0]), /degraded to semantic/);
    } finally {
        console.warn = originalWarn;
        resetDegradedExtractionWarnings();
    }
});

test('does not warn when extraction stays primary', async () => {
    resetDegradedExtractionWarnings();
    const warnings = [];
    const originalWarn = console.warn;
    console.warn = (...args) => warnings.push(args);
    try {
        const browser = {
            async call() {
                return { url: 'https://example/aimode', elements: [], meta: { strategyUsed: 'primary' } };
            },
        };
        const aiMode = new GoogleAiMode(browser, { googleUrl: 'https://google.com/aimode' });
        await aiMode.snapshot({ id: 'primary-session', browserId: 'chrome', tabId: 1 });
        assert.equal(warnings.length, 0);
    } finally {
        console.warn = originalWarn;
        resetDegradedExtractionWarnings();
    }
});

test('snapshotDiagnostics reports URL, strategy and visible control counts', () => {
    const snapshot = {
        url: 'https://example/aimode',
        meta: { strategyUsed: 'text-fallback' },
        elements: [
            { ref: 'b1', tag: 'button', role: 'button', name: 'Отправить', width: 40, height: 40 },
            { ref: 'i1', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос', width: 100, height: 20 },
            { ref: 'hidden', tag: 'button', role: 'button', name: 'Скрытая', width: 0, height: 0 },
        ],
    };
    assert.equal(countVisibleButtons(snapshot), 1);
    assert.equal(countVisibleInputs(snapshot), 1);
    assert.match(snapshotDiagnostics(snapshot), /URL=https:\/\/example\/aimode/);
    assert.match(snapshotDiagnostics(snapshot), /strategyUsed=text-fallback/);
    assert.match(snapshotDiagnostics(snapshot), /visibleButtons=1/);
    assert.match(snapshotDiagnostics(snapshot), /visibleInputs=1/);
});

test('timeout error is enriched with snapshot diagnostics', async () => {
    resetDegradedExtractionWarnings();
    let submitted = false;
    const browser = {
        async list() { return [{ id: 'chrome', tabs: [] }]; },
        async call(browserId, action) {
            if (action === 'open_tab') return { tabId: 5 };
            if (action === 'type') return { ok: true };
            if (action === 'click' || action === 'press') { submitted = true; return { ok: true }; }
            if (action === 'snapshot') {
                if (!submitted) {
                    return {
                        url: 'https://example/aimode',
                        text: inputPage,
                        elements: [
                            { ref: 'ask', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос' },
                            { ref: 'send', tag: 'button', role: 'button', name: 'Отправить' },
                        ],
                        meta: { strategyUsed: 'text-fallback' },
                    };
                }
                return {
                    url: 'https://example/aimode',
                    text: inputPage,
                    elements: [
                        { ref: 'ask', tag: 'textarea', role: 'textbox', name: 'Задайте вопрос', value: '' },
                    ],
                    meta: { strategyUsed: 'text-fallback' },
                };
            }
            throw new Error('Unexpected action ' + action);
        },
    };
    const aiMode = new GoogleAiMode(browser, {
        node: 'test',
        browserId: '',
        googleUrl: 'https://google.com/aimode',
        timeoutMs: 50,
        pollIntervalMs: 1,
    });
    await assert.rejects(
        aiMode.prompt({ id: 'timeout-diag' }, 'Тест'),
        /Snapshot diagnostics: URL=https:\/\/example\/aimode, strategyUsed=text-fallback, visibleButtons=0, visibleInputs=1\./
    );
});
