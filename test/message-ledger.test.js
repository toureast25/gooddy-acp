const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { appendEntry, findEntry, ledgerPath, messageKey, readEntries, sha256, updateEntry } = require('../src/message-ledger');
const { GoogleAiMode } = require('../src/google-ai-mode');

function tempHome() {
    return fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-ledger-'));
}

test('messageKey is stable for a retry and differs for a new turn or text', () => {
    const base = { chatId: 'c1', turnIndex: 2, round: 0, text: 'привет', attachments: [] };
    assert.equal(messageKey(base), messageKey({ ...base }));
    assert.notEqual(messageKey(base), messageKey({ ...base, turnIndex: 3 }));
    assert.notEqual(messageKey(base), messageKey({ ...base, text: 'пока' }));
    assert.notEqual(messageKey(base), messageKey({ ...base, attachments: [{ name: 'a.txt', data: Buffer.from('x') }] }));
});

test('appendEntry, findEntry and updateEntry keep the latest state', () => {
    const home = tempHome();
    const file = ledgerPath(home);
    const entry = { key: 'k', status: 'sending', text: 'x', at: new Date().toISOString() };
    appendEntry(file, entry);
    assert.equal(findEntry(file, 'k').status, 'sending');
    updateEntry(file, { ...entry, status: 'sent' });
    assert.equal(findEntry(file, 'k').status, 'sent');
    assert.equal(readEntries(file).length, 2);
});

test('recoverAnswer returns a new answer from the dialogue and records it', async () => {
    const home = tempHome();
    const entry = { key: 'k', status: 'sent', baselineHash: sha256('old'), text: 'x', at: new Date().toISOString() };
    appendEntry(ledgerPath(home), entry);
    const ai = {
        config: { home, timeoutMs: 1000, pollIntervalMs: 10, responseHeading: '', format: 'markdown' },
        snapshot: async () => ({ aiMarkdown: 'Ответ в режиме ИИ\nRecovered answer', text: '' }),
    };
    const answer = await GoogleAiMode.prototype.recoverAnswer.call(ai, {}, entry);
    assert.equal(answer, 'Recovered answer');
    assert.equal(findEntry(ledgerPath(home), 'k').status, 'answered');
});
