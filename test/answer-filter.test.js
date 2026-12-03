const test = require('node:test');
const assert = require('node:assert/strict');
const { AnswerArtifactFilter, cleanAnswerText } = require('../src/answer-filter');

test('removes a separate trailing Google file card', () => {
    assert.equal(cleanAnswerText('**gooddy-acp**\n\n- Ваш файл\n\n   ·\n'), '**gooddy-acp**');
    assert.equal(cleanAnswerText('OK\n\n- Your file\n\n·\n'), 'OK');
    assert.equal(cleanAnswerText('OK\n\nПоказать больше\n'), 'OK');
});

test('keeps an artifact-like line inside the answer', () => {
    const text = 'Список:\n\n- Ваш файл\n\nЭто часть ответа.';
    assert.equal(cleanAnswerText(text), text);
});

test('keeps an artifact-like line without a blank boundary', () => {
    const text = 'Первая строка\n- Ваш файл';
    assert.equal(cleanAnswerText(text), text);
});

test('streaming filter drops the card split across chunks', () => {
    const filter = new AnswerArtifactFilter();
    let out = filter.push('**gooddy-acp**\n\n- Ва');
    out += filter.push('ш файл\n\n   ·\n');
    out += filter.finish();
    assert.equal(out.trim(), '**gooddy-acp**');
});

test('streaming filter keeps an artifact-like line followed by text', () => {
    const filter = new AnswerArtifactFilter();
    let out = filter.push('Список:\n\n- Ваш файл\n\nДальше текст\n');
    out += filter.finish();
    assert.equal(out, 'Список:\n\n- Ваш файл\n\nДальше текст\n');
});

test('keeps the closing question when a file card appears earlier in the answer', () => {
    const { latestAnswer } = require('../src/google-ai-mode');
    const markdown = 'Ответ в режиме ИИ\n\nКод\n\n- Ваш файл\n\nПримечание.\n\nНужно ли адаптировать запрос?\n\nПопробовать без персонализации';
    const answer = latestAnswer({ aiMarkdown: markdown, text: '' });
    assert.match(answer, /Нужно ли адаптировать запрос\?/);
    assert.match(answer, /Примечание/);
});
