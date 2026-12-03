const test = require('node:test');
const assert = require('node:assert/strict');
const { parseToolCalls, validateToolArguments, buildToolManifest, buildToolInstructions, ToolBlockFilter } = require('../src/tools');

test('parses only explicit gooddy-tools blocks', () => {
    const calls = parseToolCalls('before\n```gooddy-tools\n{"tool":"mcp__demo__echo","arguments":{"text":"hi"}}\n```\nafter');
    assert.deepEqual(calls, [{ id: 'mcp__demo__echo', arguments: { text: 'hi' } }]);
    assert.throws(() => parseToolCalls('```gooddy-tools\nnot-json\n```'), /invalid/);
});

test('parses a rendered tool block returned without Markdown fences', () => {
    const text = 'Before\ngooddy-tools\n{"tool":"coddy_agent:general","arguments":{"body":"Run a task"}}\n\nИспользуйте код с осторожностью.\nAfter';
    assert.deepEqual(parseToolCalls(text), [{ id: 'coddy_agent:general', arguments: { body: 'Run a task' } }]);
    assert.deepEqual(parseToolCalls('The gooddy-tools protocol is described here.'), []);
});

test('tool instructions contain exact ids and complete schemas', () => {
    const inputSchema = {
        type: 'object',
        required: ['text'],
        additionalProperties: false,
        properties: {
            text: { type: 'string', minLength: 2 },
            options: { type: 'object', properties: { mode: { type: 'string', enum: ['fast', 'careful'] } } },
        },
    };
    const tools = [{ id: 'mcp__demo__echo', tool: { description: 'Echo', inputSchema } }];
    const text = buildToolInstructions(tools);
    const manifest = buildToolManifest(tools);
    assert.match(text, /mcp__demo__echo/);
    assert.match(text, /inputSchema/);
    assert.deepEqual(manifest.tools[0].inputSchema, inputSchema);
});

test('validates tool arguments against the advertised input schema', () => {
    const tool = { inputSchema: {
        type: 'object',
        required: ['text'],
        additionalProperties: false,
        properties: {
            text: { type: 'string', minLength: 2 },
            count: { type: 'integer', minimum: 1 },
            tags: { type: 'array', items: { type: 'string' } },
        },
    } };
    assert.equal(validateToolArguments(tool, { text: 'hi', count: 1, tags: ['a'] }), '');
    assert.match(validateToolArguments(tool, {}), /arguments.text is required/);
    assert.match(validateToolArguments(tool, { text: 'x' }), /too short/);
    assert.match(validateToolArguments(tool, { text: 'hi', extra: true }), /not allowed/);
    assert.match(validateToolArguments(tool, { text: 'hi', tags: [1] }), /must be string/);
});

test('stream filter hides tool protocol blocks from the user', () => {
    const filter = new ToolBlockFilter();
    let visible = '';
    for (const chunk of ['Visible ', 'before\n```gooddy-', 'tools\n{"tool":"x"}\n```\nVisible ', 'after']) visible += filter.push(chunk);
    visible += filter.finish();
    assert.equal(visible, 'Visible before\nVisible after');
});

test('stream filter handles split closing fences and case-insensitive tool markers', () => {
    const filter = new ToolBlockFilter();
    let visible = '';
    for (const chunk of ['Before\n```Gooddy-Tools\n{"tool":"x","arguments":{"text":"```"}}\n``', '`\nAfter']) {
        visible += filter.push(chunk);
    }
    visible += filter.finish();
    assert.equal(visible, 'Before\nAfter');
});

test('stream filter hides rendered tool blocks with split markers and footers', () => {
    const filter = new ToolBlockFilter();
    let visible = '';
    for (const chunk of [
        'Before\nGooddy-',
        'Tools\n{"tool":"coddy_agent:general","arguments":{"body":"Run a task"}}\n\nИспользуйте код с о',
        'сторожностью.\nAfter',
    ]) visible += filter.push(chunk);
    visible += filter.finish();
    assert.equal(visible, 'Before\nAfter');
});
