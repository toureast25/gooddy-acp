const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { normalizeDialogueUrl, saveDialogue, loadDialogue, listDialogues } = require('../src/sessions');
const { GoogleAiMode } = require('../src/google-ai-mode');

function temporaryHome(t) {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-session-test-'));
    t.after(() => fs.rmSync(home, { recursive: true, force: true }));
    return home;
}

test('dialogue identity preserves the full query including q', () => {
    const first = normalizeDialogueUrl('https://www.google.com/aimode?q=first&source=ai#fragment');
    const second = normalizeDialogueUrl('https://www.google.com/aimode?q=second&source=ai');
    assert.match(first, /[?&]q=first(?:&|$)/);
    assert.match(second, /[?&]q=second(?:&|$)/);
    assert.notEqual(first, second);
    assert.doesNotMatch(first, /#/);
    assert.equal(normalizeDialogueUrl('https://example.com/aimode?q=first'), '');
});

test('dialogue store rejects cross-session URL conflicts', (t) => {
    const home = temporaryHome(t);
    const url = 'https://www.google.com/aimode?q=unique-conflict';
    assert.equal(saveDialogue(home, 'first', url, 'First').ok, true);
    assert.deepEqual(saveDialogue(home, 'second', url), { ok: false, reason: 'conflict', sessionId: 'first' });
    assert.equal(loadDialogue(home, 'second'), null);
    assert.equal(listDialogues(home).length, 1);
});

test('dialogue store migrates legacy session URL entries', (t) => {
    const home = temporaryHome(t);
    const url = 'https://www.google.com/aimode?q=legacy';
    fs.writeFileSync(path.join(home, 'gooddy-sessions.json'), JSON.stringify({ legacy: url }));
    assert.equal(loadDialogue(home, 'legacy').url, normalizeDialogueUrl(url));
    assert.equal(saveDialogue(home, 'next', 'https://www.google.com/aimode?q=next').ok, true);
    assert.equal(listDialogues(home).length, 2);
});

test('a mapped session reopens its exact dialogue URL', async (t) => {
    const home = temporaryHome(t);
    const url = 'https://www.google.com/aimode?q=restore-me';
    saveDialogue(home, 'mapped', url, 'Mapped');
    const opened = [];
    const browser = {
        async list() { return [{ id: 'chrome', tabs: [] }]; },
        async call(browserId, action, caller, params) {
            assert.equal(action, 'open_tab');
            opened.push(params.url);
            return { tabId: 12 };
        },
    };
    const aiMode = new GoogleAiMode(browser, { home, node: 'test', browserId: '', googleUrl: 'https://google.com/aimode' });
    const session = { id: 'mapped' };
    assert.equal(await aiMode.ensureTab(session), 12);
    assert.deepEqual(opened, [normalizeDialogueUrl(url)]);
    assert.equal(session.savedUrl, normalizeDialogueUrl(url));
});

test('two live sessions cannot claim the same Google dialogue', async (t) => {
    const home = temporaryHome(t);
    const url = 'https://www.google.com/aimode?q=exclusive';
    saveDialogue(home, 'owner', url);
    const browser = {
        async list() { return [{ id: 'chrome', tabs: [{ id: 3, url }] }]; },
        async call(browserId, action) {
            if (action === 'ping') return { ok: true };
            throw new Error('No tab should be opened');
        },
    };
    const aiMode = new GoogleAiMode(browser, { home, node: 'test', browserId: '' });
    await aiMode.ensureTab({ id: 'owner' });
    await assert.rejects(aiMode.ensureTab({ id: 'intruder', savedUrl: url }), /already bound to another Coddy session/);
});
