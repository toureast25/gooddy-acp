const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { findChatId, loadChatDialogue, saveChatDialogue } = require('../src/chat-sessions');

function home(t) {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-chat-sessions-'));
    t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
    return dir;
}

function bundle(root, id, cwd, updatedAt, messages) {
    const dir = path.join(root, 'sessions', id);
    fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(path.join(dir, 'session.json'), JSON.stringify({ id, cwd, updatedAt }));
    fs.writeFileSync(path.join(dir, 'messages.json'), JSON.stringify(messages));
}

test('finds the chat of the prompt by its working directory and last user message', (t) => {
    const root = home(t);
    const cwd = 'C:/work/project';
    bundle(root, 'sess_old', cwd, '2026-12-01T10:00:00Z', [
        { role: 'user', content: 'старое' },
        { role: 'assistant', content: 'ответ' },
    ]);
    bundle(root, 'sess_current', cwd, '2026-12-01T12:00:00Z', [
        { role: 'user', content: 'старое' },
        { role: 'assistant', content: 'ответ' },
        { role: 'user', content: 'продолжим' },
    ]);
    bundle(root, 'sess_other', 'C:/another', '2026-12-01T13:00:00Z', [
        { role: 'user', content: 'продолжим' },
    ]);
    assert.equal(findChatId(root, cwd, 'продолжим'), 'sess_current');
    assert.equal(findChatId(root, cwd, 'продолжим'), 'sess_current');
    assert.equal(findChatId(root, cwd, 'нет такого'), '');
    assert.equal(findChatId(root, 'C:/missing', 'продолжим'), '');
});

test('matches a replayed history blob that contains the message', (t) => {
    const root = home(t);
    const cwd = 'C:/work';
    bundle(root, 'sess_blob', cwd, '2026-12-01T12:00:00Z', [
        { role: 'user', content: 'The conversation so far\n\n## User (the message to answer)\nпродолжим' },
    ]);
    assert.equal(findChatId(root, cwd, 'продолжим'), 'sess_blob');
});

test('keeps and reads the Google dialogue of a chat', (t) => {
    const root = home(t);
    const url = 'https://www.google.com/search?udm=50&q=chat';
    assert.equal(saveChatDialogue(root, 'sess_a', url, 'Chat'), true);
    assert.deepEqual(loadChatDialogue(root, 'sess_a'), { url: 'https://www.google.com/search?udm=50&q=chat', title: 'Chat' });
    assert.equal(loadChatDialogue(root, 'sess_missing'), null);
    assert.equal(saveChatDialogue(root, 'sess_b', 'https://example.com/', 'x'), false);
});
