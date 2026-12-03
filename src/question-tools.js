// Asking the user is an ACP request from the agent to the client, not a tool
// on the Coddy HTTP API. Coddy renders `elicitation/create` as a form when the
// client advertises that capability and `session/request_question` otherwise.
// Both are supported here, so the tool works in the desktop app and in a bare
// ACP client.

function optionList(value) {
    if (!Array.isArray(value)) return [];
    const options = [];
    for (const item of value) {
        if (typeof item === 'string' && item.trim()) {
            options.push({ label: item.trim(), description: '' });
            continue;
        }
        if (!item || typeof item !== 'object') continue;
        const label = String(item.label || item.value || '').trim();
        if (!label) continue;
        options.push({ label, description: String(item.description || '').trim() });
    }
    return options;
}

function normalizeOne(item, fallbackText) {
    if (!item || typeof item !== 'object') throw new Error('each question must be an object');
    const question = String(item.question || fallbackText || '').trim();
    if (!question) throw new Error('question is required');
    const options = optionList(item.options);
    const multiple = Boolean(item.multiple);
    const custom = item.custom === undefined ? true : Boolean(item.custom);
    if (!options.length && !custom) throw new Error('options are required when custom is false');
    if (multiple && !options.length) throw new Error('multiple requires options');
    return { question, options, multiple, custom };
}

function normalizeQuestions(args) {
    const list = [];
    if (Array.isArray(args.questions) && args.questions.length) {
        for (const item of args.questions) list.push(normalizeOne(item));
    } else {
        list.push(normalizeOne(args, args.question));
    }
    return list;
}

function choiceSchema(question) {
    if (question.options.some((option) => option.description)) {
        return {
            type: 'string',
            oneOf: question.options.map((option) => ({
                const: option.label,
                title: option.description ? option.label + ' — ' + option.description : option.label,
            })),
        };
    }
    return { type: 'string', enum: question.options.map((option) => option.label) };
}

function fieldSchema(question) {
    const labels = question.options.map((option) => option.label);
    if (question.multiple) {
        const field = {
            type: 'array',
            title: question.question,
            items: choiceSchema(question),
        };
        if (question.custom) field.description = 'Choose one or more, or type another answer below.';
        return field;
    }
    if (question.options.length && !question.custom) {
        return { ...choiceSchema(question), title: question.question };
    }
    const field = { type: 'string', title: question.question };
    field.description = labels.length
        ? 'Suggested answers: ' + labels.join('; ') + '. You may answer in your own words.'
        : 'Free-form answer.';
    return field;
}

function elicitationSchema(questions) {
    const properties = {};
    const required = [];
    questions.forEach((question, index) => {
        const key = 'q' + (index + 1);
        properties[key] = fieldSchema(question);
        if (question.options.length && !question.custom) required.push(key);
        if (question.multiple && question.custom) {
            properties[key + '_other'] = { type: 'string', title: 'Other (optional)' };
        }
    });
    return { type: 'object', properties, ...(required.length ? { required } : {}) };
}

function questionPayload(questions) {
    return questions.map((question) => ({
        question: question.question,
        ...(question.options.length ? { options: question.options } : {}),
        ...(question.multiple ? { multiple: true } : {}),
        ...(question.custom === false ? { custom: false } : {}),
    }));
}

function valuesFromField(value, other) {
    const values = [];
    if (Array.isArray(value)) {
        for (const item of value) {
            const text = String(item ?? '').trim();
            if (text) values.push(text);
        }
    } else if (value !== undefined && value !== null) {
        const text = String(value).trim();
        if (text) values.push(text);
    }
    const extra = String(other ?? '').trim();
    if (extra && !values.includes(extra)) values.push(extra);
    return values;
}

function formatAnswers(questions, answers) {
    const lines = [];
    questions.forEach((question, index) => {
        const values = answers[index] || [];
        lines.push('- ' + question.question + ': ' + (values.length ? values.join(', ') : '(no answer)'));
    });
    return lines.join('\n');
}

function questionTool(session, config, client) {
    return {
        id: 'question',
        tool: {
            name: 'question',
            description: 'Ask the user a question when a decision cannot be inferred and guessing would waste work. Provide short options when the choice is finite; set custom to true (the default) to let the user answer in their own words. Do not ask about things you can discover with read, grep or run_command. The user sees the question in Coddy and the answer comes back as this tool result.',
            inputSchema: {
                type: 'object',
                properties: {
                    question: { type: 'string', description: 'Question text. Use either this or questions.' },
                    options: {
                        type: 'array',
                        description: 'Optional answers the user can pick from.',
                        items: {
                            type: 'object',
                            properties: {
                                label: { type: 'string' },
                                description: { type: 'string' },
                            },
                            required: ['label'],
                            additionalProperties: false,
                        },
                    },
                    multiple: { type: 'boolean', description: 'Allow selecting more than one option.' },
                    custom: { type: 'boolean', description: 'Allow a free-form answer in addition to the options (default true). Set false for a closed choice.' },
                    questions: {
                        type: 'array',
                        description: 'Several questions in one prompt. Each item has question, options, multiple and custom.',
                        items: {
                            type: 'object',
                            properties: {
                                question: { type: 'string' },
                                options: {
                                    type: 'array',
                                    items: {
                                        type: 'object',
                                        properties: {
                                            label: { type: 'string' },
                                            description: { type: 'string' },
                                        },
                                        required: ['label'],
                                        additionalProperties: false,
                                    },
                                },
                                multiple: { type: 'boolean' },
                                custom: { type: 'boolean' },
                            },
                            required: ['question'],
                            additionalProperties: false,
                        },
                    },
                },
                additionalProperties: false,
            },
        },
        async handler(args, signal) {
            const questions = normalizeQuestions(args);
            const toolCallId = 'gooddy_question_' + Date.now().toString(36);
            const timeoutMs = Number(config.questionTimeoutMs) > 0 ? Number(config.questionTimeoutMs) : 300000;

            if (client.elicitation) {
                const result = await client.request('elicitation/create', {
                    sessionId: session.id,
                    toolCallId,
                    message: questions.length === 1 ? questions[0].question : 'Please answer the questions.',
                    mode: 'form',
                    requestedSchema: elicitationSchema(questions),
                }, timeoutMs, signal);
                if (result?.action && result.action !== 'accept') {
                    return result.action === 'decline' ? 'The user declined to answer.' : 'The question was cancelled.';
                }
                const content = result?.content || {};
                const answers = questions.map((question, index) => valuesFromField(
                    content['q' + (index + 1)],
                    content['q' + (index + 1) + '_other'],
                ));
                return 'The user answered:\n' + formatAnswers(questions, answers);
            }

            const result = await client.request('session/request_question', {
                sessionId: session.id,
                requestId: 'q_' + Date.now().toString(36),
                toolCallId,
                questions: questionPayload(questions),
            }, timeoutMs, signal);
            const raw = Array.isArray(result?.answers) ? result.answers : [];
            const answers = questions.map((question, index) => valuesFromField(raw[index]));
            const empty = answers.every((values) => !values.length);
            if (empty) return 'The user did not answer the question.';
            return 'The user answered:\n' + formatAnswers(questions, answers);
        },
    };
}

function createQuestionTools(session, config = {}, client = {}) {
    if (typeof client.request !== 'function') return [];
    return [questionTool(session, config, client)];
}

module.exports = { createQuestionTools, normalizeQuestions };
