const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { createMemoryTools, memoryRoots } = require('../src/memory-tools');

function sandbox() {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-memory-home-'));
    const cwd = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-memory-cwd-'));
    const tools = createMemoryTools({ cwd }, { home });
    assert.deepEqual(tools.map((entry) => entry.id), ['memory']);
    return { home, cwd, memory: tools[0] };
}

test('memory roots follow the Coddy layout for the project and the user', () => {
    const { home, cwd } = sandbox();
    assert.deepEqual(memoryRoots({ cwd }, { home }), {
        project: path.join(cwd, '.coddy', 'memory'),
        global: path.join(home, 'memory'),
    });
});

test('memory save creates parent folders, append keeps the earlier note and read returns it', async () => {
    const { memory } = sandbox();
    assert.match(await memory.handler({ action: 'save', path: 'preferences/language.md', content: 'Отвечай по-русски.' }), /Saved replace project:preferences\/language\.md/);
    await memory.handler({ action: 'save', path: 'preferences/language.md', content: 'Коротко и по делу.', mode: 'append' });
    const note = await memory.handler({ action: 'read', path: 'preferences/language.md' });
    assert.equal(note, '[project:preferences/language.md]\nОтвечай по-русски.\nКоротко и по делу.');
    assert.match(await memory.handler({ action: 'save', path: 'preferences/language.md', content: 'Только по-русски.' }), /Saved replace/);
    assert.equal(await memory.handler({ action: 'read', path: 'preferences/language.md' }), '[project:preferences/language.md]\nТолько по-русски.');
});

test('memory list and search span the project and the user store', async () => {
    const { home, memory } = sandbox();
    fs.mkdirSync(path.join(home, 'memory'), { recursive: true });
    fs.writeFileSync(path.join(home, 'memory', 'user.md'), 'Пользователь: Вячеслав\nЧасовой пояс: MSK\n', 'utf8');
    await memory.handler({ action: 'save', path: 'decisions/tests.md', content: 'Тесты запускаются через npm test.' });

    const listing = await memory.handler({ action: 'list', scope: 'all' });
    assert.match(listing, /project: 1 note/);
    assert.match(listing, /decisions\/tests\.md/);
    assert.match(listing, /global: 1 note/);
    assert.match(listing, /user\.md/);

    const projectHit = await memory.handler({ action: 'search', query: 'npm test', scope: 'all' });
    assert.match(projectHit, /^Found 1 matching line/m);
    assert.match(projectHit, /project:decisions\/tests\.md:1: Тесты запускаются через npm test\./);

    const globalHit = await memory.handler({ action: 'search', query: 'Вячеслав', scope: 'all' });
    assert.match(globalHit, /global:user\.md:1: Пользователь: Вячеслав/);

    assert.match(await memory.handler({ action: 'search', query: 'ничего-такого-нет', scope: 'all' }), /No memory entries match/);
});

test('memory mkdir and delete keep the store tidy', async () => {
    const { memory } = sandbox();
    assert.match(await memory.handler({ action: 'mkdir', scope: 'global', path: 'projects' }), /Created folder global:projects/);
    await memory.handler({ action: 'save', scope: 'global', path: 'projects/old.md', content: 'Устарело.' });
    assert.match(await memory.handler({ action: 'delete', scope: 'global', path: 'projects/old.md' }), /Deleted global:projects\/old\.md/);
    await assert.rejects(memory.handler({ action: 'delete', scope: 'global', path: 'projects/old.md' }), /no such note/);
    await assert.rejects(memory.handler({ action: 'delete', scope: 'global', path: 'projects' }), /files only/);
});

test('memory refuses paths outside its roots and action-specific scope mistakes', async () => {
    const { memory } = sandbox();
    await assert.rejects(memory.handler({ action: 'save', path: '../escape.md', content: 'x' }), /inside the memory root/);
    await assert.rejects(memory.handler({ action: 'read', path: '..\\..\\secret.md' }), /inside the memory root/);
    await assert.rejects(memory.handler({ action: 'read', path: 'note.md', scope: 'all' }), /only valid for list and search/);
    await assert.rejects(memory.handler({ action: 'save', path: 'note.md' }), /content is required/);
    await assert.rejects(memory.handler({ action: 'search', query: 'x', scope: 'elsewhere' }), /scope must be project, global or all/);
    await assert.rejects(memory.handler({ action: 'explode' }), /unknown memory action/);
});
