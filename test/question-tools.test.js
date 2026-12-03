const test = require('node:test');
const assert = require('node:assert/strict');
const { createQuestionTools, normalizeQuestions } = require('../src/question-tools');

function client(capabilities = {}) {
    const calls = [];
    return {
        calls,
        elicitation: Boolean(capabilities.form),
        request(method, params) {
            calls.push({ method, params });
            return capabilities.answer ? capabilities.answer(method, params) : {};
        },
    };
}

test('question tool normalizes a single question and a question array', () => {
    assert.deepEqual(normalizeQuestions({ question: 'Pick', options: ['A', { label: 'B', description: 'second' }] }), [
        {
            question: 'Pick',
            options: [{ label: 'A', description: '' }, { label: 'B', description: 'second' }],
            multiple: false,
            custom: true,
        },
    ]);
    assert.equal(normalizeQuestions({ questions: [{ question: 'One' }, { question: 'Two', multiple: true, options: ['x'] }] }).length, 2);
    assert.throws(() => normalizeQuestions({ options: [] }), /question is required/);
});

test('question tool uses elicitation when the client supports forms', async () => {
    const signals = client({
        form: true,
        answer: () => ({ action: 'accept', content: { q1: 'Rust', q2_other: 'SQLite' } }),
    });
    const session = { id: 'gooddy_test' };
    const [entry] = createQuestionTools(session, {}, signals);
    const result = await entry.handler({
        questions: [
            { question: 'Stack?', options: ['Go', 'Rust'], custom: false },
            { question: 'Storage?', options: ['Postgres'], multiple: true },
        ],
    });
    assert.equal(signals.calls[0].method, 'elicitation/create');
    assert.equal(signals.calls[0].params.sessionId, 'gooddy_test');
    assert.match(result, /Stack\?: Rust/);
    assert.match(result, /Storage\?: SQLite/);
});

test('question tool falls back to session/request_question without form support', async () => {
    const signals = client({
        answer: () => ({ answers: [['Go'], ['Postgres']] }),
    });
    const [entry] = createQuestionTools({ id: 'gooddy_test' }, {}, signals);
    const result = await entry.handler({
        questions: [
            { question: 'Stack?', options: ['Go', 'Rust'] },
            { question: 'DB?', options: ['Postgres'] },
        ],
    });
    assert.equal(signals.calls[0].method, 'session/request_question');
    assert.match(result, /Stack\?: Go/);
    assert.match(result, /DB\?: Postgres/);
});

test('question tool reports declined, cancelled and unanswered questions', async () => {
    const declined = client({ form: true, answer: () => ({ action: 'decline' }) });
    const [entry] = createQuestionTools({ id: 'gooddy_test' }, {}, declined);
    assert.equal(await entry.handler({ question: 'Go?' }), 'The user declined to answer.');

    const cancelled = client({ form: true, answer: () => ({ action: 'cancel' }) });
    const [cancelledEntry] = createQuestionTools({ id: 'gooddy_test' }, {}, cancelled);
    assert.equal(await cancelledEntry.handler({ question: 'Go?' }), 'The question was cancelled.');

    const empty = client({ answer: () => ({ answers: [[]] }) });
    const [emptyEntry] = createQuestionTools({ id: 'gooddy_test' }, {}, empty);
    assert.equal(await emptyEntry.handler({ question: 'Go?' }), 'The user did not answer the question.');
});
