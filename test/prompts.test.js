const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { DEFAULT_PROMPTS, ensurePrompts, readPrompts, renderPrompt } = require('../src/prompts');

test('reads the default prompts when the file is missing or broken', () => {
    assert.equal(readPrompts('').toolResults, DEFAULT_PROMPTS.toolResults);
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-prompts-'));
    const file = path.join(dir, 'prompts.json');
    assert.equal(readPrompts(file).toolResults, DEFAULT_PROMPTS.toolResults);
    fs.writeFileSync(file, '{broken');
    assert.equal(readPrompts(file).toolResults, DEFAULT_PROMPTS.toolResults);
});

test('a prompts file overrides individual fields and keeps the rest', () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-prompts-'));
    const file = path.join(dir, 'prompts.json');
    fs.writeFileSync(file, JSON.stringify({
        toolResults: 'CUSTOM RESULTS PROMPT',
        toolManifest: { rulesTitle: 'CUSTOM RULES' },
    }));
    const prompts = readPrompts(file);
    assert.equal(prompts.toolResults, 'CUSTOM RESULTS PROMPT');
    assert.equal(prompts.toolManifest.rulesTitle, 'CUSTOM RULES');
    assert.equal(prompts.toolManifest.header, DEFAULT_PROMPTS.toolManifest.header);
    assert.equal(prompts.toolManifest.guidance.read, DEFAULT_PROMPTS.toolManifest.guidance.read);
});

test('ensurePrompts writes the defaults once', () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-prompts-'));
    const file = path.join(dir, 'nested', 'prompts.json');
    assert.equal(ensurePrompts(file), true);
    assert.equal(ensurePrompts(file), false);
    assert.equal(readPrompts(file).toolResults, DEFAULT_PROMPTS.toolResults);
});

test('renderPrompt fills known placeholders and leaves unknown ones', () => {
    assert.equal(renderPrompt('a {x} {y}', { x: 1 }), 'a 1 {y}');
});
