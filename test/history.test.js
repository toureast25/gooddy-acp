const test = require('node:test');
const assert = require('node:assert/strict');
const { splitHistoryPrompt } = require('../src/history');

const CODDY_HISTORY = [
    'The conversation so far, which you are continuing. Answer the last user message.',
    '',
    '## User',
    'ghbdtn',
    '',
    '## Assistant',
    'Привет!',
    '',
    '## User (the message to answer)',
    'на чем мы остановились?',
].join('\n');

test('splits Coddy compacted history from the message to answer', () => {
    const split = splitHistoryPrompt(CODDY_HISTORY);
    assert.ok(split);
    assert.equal(split.message, 'на чем мы остановились?');
    assert.match(split.history, /^The conversation so far/);
    assert.match(split.history, /## Assistant\nПривет!/);
    assert.doesNotMatch(split.history, /на чем мы остановились\?/);
});

test('keeps a multi-line message after the answer marker', () => {
    const split = splitHistoryPrompt(CODDY_HISTORY + '\nвторая строка');
    assert.equal(split.message, 'на чем мы остановились?\nвторая строка');
});

test('splits the Russian answer marker', () => {
    const split = splitHistoryPrompt(CODDY_HISTORY.replace('## User (the message to answer)', '## Пользователь (сообщение, на которое нужно ответить)'));
    assert.equal(split.message, 'на чем мы остановились?');
});

test('ignores an ordinary prompt and a transcript without a message marker', () => {
    assert.equal(splitHistoryPrompt('на чем мы остановились?'), null);
    assert.equal(splitHistoryPrompt(CODDY_HISTORY.split('## User (the message to answer)')[0]), null);
    assert.equal(splitHistoryPrompt(''), null);
    assert.equal(splitHistoryPrompt(undefined), null);
});

test('does not split when the marker has no message after it', () => {
    const head = CODDY_HISTORY.split('## User (the message to answer)')[0];
    assert.equal(splitHistoryPrompt(head + '## User (the message to answer)\n   '), null);
});
