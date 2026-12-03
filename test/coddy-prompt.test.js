const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { buildCoddySystemPrompt, renderGoTemplate } = require('../src/coddy-prompt');
const { buildContextAttachments } = require('../src/context');
const { DEFAULT_PROMPTS } = require('../src/prompts');

function tempDir(prefix) {
    return fs.mkdtempSync(path.join(os.tmpdir(), prefix));
}

test('renders Go template fields and if/else blocks', () => {
    assert.equal(renderGoTemplate('A{{if .X}}B{{else}}C{{end}}D', { X: true }), 'ABD');
    assert.equal(renderGoTemplate('A{{if .X}}B{{else}}C{{end}}D', { X: false }), 'ACD');
    assert.equal(renderGoTemplate('{{.CWD}}', { CWD: 'x' }), 'x');
    assert.equal(renderGoTemplate('{{if .Outer}}{{if .Inner}}I{{end}}{{end}}', { Outer: true, Inner: false }), '');
});

test('uses an explicit session prompt when Coddy sends one', () => {
    const result = buildCoddySystemPrompt({
        config: { home: tempDir('gooddy-home-') },
        session: { cwd: tempDir('gooddy-cwd-'), systemPrompt: 'SESSION PROMPT' },
    });
    assert.equal(result.text, 'SESSION PROMPT');
    assert.equal(result.source, 'session');
});

test('falls back to the built-in Coddy agent prompt and fills placeholders', () => {
    const home = tempDir('gooddy-home-');
    const cwd = tempDir('gooddy-cwd-');
    const result = buildCoddySystemPrompt({
        config: { home, configFile: path.join(home, 'config.yaml') },
        session: { cwd, id: 'sess_test' },
        tools: [{ id: 'read', tool: { description: 'read files' } }],
    });
    assert.match(result.text, /You are Coddy, an AI coding agent/);
    assert.ok(result.text.includes(cwd));
    assert.ok(result.text.includes('read files'));
    assert.equal(result.text.includes('{{'), false);
    assert.match(result.source, /^builtin:/);
});

test('a prompts.dir template overrides the built-in prompt', () => {
    const home = tempDir('gooddy-home-');
    const dir = path.join(home, 'prompts');
    fs.mkdirSync(dir);
    fs.writeFileSync(path.join(dir, 'agent.md'), 'CUSTOM {{.CWD}} {{if .Rules}}RULES{{end}}');
    fs.writeFileSync(path.join(home, 'config.yaml'), 'prompts:\n  dir: "' + dir.replace(/\\/g, '/') + '"\n');
    const result = buildCoddySystemPrompt({
        config: { home, configFile: path.join(home, 'config.yaml') },
        session: { cwd: 'C:/work' },
    });
    assert.match(result.text, /^CUSTOM C:\/work/);
    assert.match(result.source, /^template:/);
});

test('context attachments carry the rendered Coddy system prompt', () => {
    const home = tempDir('gooddy-home-');
    const cwd = tempDir('gooddy-cwd-');
    const context = buildContextAttachments({
        config: { home, configFile: path.join(home, 'config.yaml') },
        session: { cwd, mode: 'agent', id: 'sess_test' },
        tools: [],
        prompts: DEFAULT_PROMPTS,
    });
    assert.ok(context.attachments.some((item) => item.name === 'coddy-system-prompt.md'));
    assert.ok(context.systemPrompt.chars > 0);
});
