const test = require('node:test');
const assert = require('node:assert/strict');
const {
    CODDY_COMPACTION_INSTRUCTION,
    estimateTokens,
    shouldCompact,
    compactionPrompt,
    handoffPrompt,
} = require('../src/compaction');

const config = {
    compactEnabled: true,
    compactAuto: true,
    contextWindowTokens: 1000,
    compactThresholdPercent: 70,
    compactKeepRecentTurns: 2,
};

test('uses Coddy compaction instruction and conservative token estimate', () => {
    assert.match(CODDY_COMPACTION_INSTRUCTION, /user's goals, requirements, and constraints/);
    assert.match(CODDY_COMPACTION_INSTRUCTION, /Exact file paths, function\/type names/);
    assert.match(compactionPrompt(), /this Google AI Mode conversation/);
    assert.equal(estimateTokens('12345678'), 4);
    assert.equal(estimateTokens('abc'), 2);
});

test('automatic compaction triggers only for an existing dialogue above threshold', () => {
    assert.equal(shouldCompact({ contextTokens: 0, tabId: 1 }, 'next', config), false);
    assert.equal(shouldCompact({ contextTokens: 600, tabId: 0 }, 'next', config), false);
    assert.equal(shouldCompact({ contextTokens: 698, tabId: 1 }, 'x', config), false);
    assert.equal(shouldCompact({ contextTokens: 698, tabId: 1 }, 'xxx', config), true);
    assert.equal(shouldCompact({ contextTokens: 900, tabId: 1 }, 'next', { ...config, compactAuto: false }), false);
});

test('a zero or missing context window disables automatic compaction', () => {
    assert.equal(shouldCompact({ contextTokens: 5000, tabId: 1 }, 'next', { ...config, contextWindowTokens: 0 }), false);
    assert.equal(shouldCompact({ contextTokens: 5000, tabId: 1 }, 'next', { ...config, contextWindowTokens: undefined }), false);
    assert.equal(shouldCompact({ contextTokens: 5000, tabId: 1 }, 'next', { ...config, contextWindowTokens: -1 }), false);
});

test('handoff keeps summary and only the configured recent turns', () => {
    const turns = [
        { user: 'first', assistant: 'one' },
        { user: 'second', assistant: 'two' },
        { user: 'third', assistant: 'three' },
    ];
    const prompt = handoffPrompt('Project: module.\nNext: tests.', turns, 2);
    assert.match(prompt, /Project: module/);
    assert.match(prompt, /User:\nsecond/);
    assert.match(prompt, /User:\nthird/);
    assert.doesNotMatch(prompt, /User:\nfirst/);
    assert.doesNotMatch(handoffPrompt('summary', turns, 0), /Recent turns/);
});
