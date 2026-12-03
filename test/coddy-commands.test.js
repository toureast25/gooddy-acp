const test = require('node:test');
const assert = require('node:assert/strict');
const { CoddyCommands } = require('../src/coddy-commands');

function schemaDocument() {
    return {
        paths: {
            '/coddy/scheduler/jobs': {
                post: {
                    summary: 'Create a native Coddy job',
                    requestBody: { content: { 'application/json': { schema: { $ref: '#/components/schemas/Job' } } } },
                },
            },
            '/coddy/scheduler/jobs/{job_id}/run': {
                post: {
                    summary: 'Run a native Coddy job',
                    parameters: [{ in: 'path', name: 'job_id', required: true, schema: { type: 'string' } }],
                },
            },
            '/coddy/sessions/{id}/workspace/tree': {
                get: {
                    summary: 'List current workspace',
                    parameters: [
                        { in: 'path', name: 'id', required: true, schema: { type: 'string' } },
                        { in: 'query', name: 'path_rel', schema: { type: 'string' } },
                    ],
                },
            },
            '/coddy/sessions/{id}/queue': {
                parameters: [{ in: 'path', name: 'id', required: true, schema: { type: 'string' } }],
                post: {
                    summary: 'Queue a follow-up',
                    requestBody: { content: { 'application/json': { schema: {
                        type: 'object', required: ['text'], properties: { text: { type: 'string' } },
                    } } } },
                },
            },
            '/coddy/scheduler/jobs/{job_id}/trust': {
                post: { summary: 'Trust a job' },
            },
            '/coddy/config': {
                get: { summary: 'Read global configuration' },
            },
        },
        components: {
            schemas: {
                Job: {
                    type: 'object',
                    required: ['body'],
                    properties: {
                        body: { type: 'string' },
                        agent: { type: 'string' },
                        permission_mode: { type: 'string', enum: ['ask', 'accept_edits', 'bypass'] },
                    },
                },
            },
        },
    };
}

function client(responses, options = {}, config = {}) {
    const calls = [];
    const queue = [...responses];
    return {
        calls,
        commands: new CoddyCommands({ baseUrl: 'http://coddy.test', token: 'secret', nativeTaskTimeoutMs: 1000, ...config }, {
            parentSessionId: 'sess_parent',
            randomBytes: (size) => Buffer.alloc(size, 0x42),
            async fetch(url, init) {
                calls.push({ url, init });
                const next = queue.shift();
                if (next instanceof Error) throw next;
                return new Response(JSON.stringify(next ?? {}), { status: 200, headers: { 'Content-Type': 'application/json' } });
            },
            ...options,
        }),
    };
}

const session = { id: 'gooddy_child', cwd: 'C:/work', savedUrl: 'https://www.google.com/search?udm=50&q=bound' };

test('discovers session operations and immediate agents but hides the raw scheduler by default', async () => {
    const h = client([schemaDocument(), { items: [
        { name: 'general', trusted: true },
        { name: 'custom', trusted: true, tools: ['grep', 'write'] },
        { name: 'hidden', hidden: true, trusted: true },
    ] }]);
    const tools = await h.commands.discover(session);
    assert.ok(!tools.some((entry) => entry.id.startsWith('coddy_api:') && entry.id.includes('/scheduler/')), 'scheduler tools must stay hidden');
    assert.deepEqual(tools.slice(0, 2).map((entry) => entry.id), [
        'coddy_api:POST:/coddy/sessions/{id}/queue',
        'coddy_api:GET:/coddy/sessions/{id}/workspace/tree',
    ]);
    assert.equal(tools[0].tool.inputSchema.properties.id, undefined);
    assert.deepEqual(tools[0].tool.inputSchema.required, ['text']);
    assert.ok(!tools.some((entry) => entry.id.includes('/trust') || entry.id.includes('/config')));
    const native = tools.find((entry) => entry.id === 'coddy_agent:custom');
    assert.match(native.tool.description, /grep, write/);
    assert.deepEqual(native.tool.inputSchema.required, ['body']);
    assert.deepEqual(Object.keys(native.tool.inputSchema.properties).sort(), ['body', 'description']);
    assert.equal(native.tool.inputSchema.properties.agent, undefined);
    assert.equal(h.calls[1].url, 'http://coddy.test/coddy/subagents?cwd=C%3A%2Fwork');
});

test('the raw scheduler is advertised only when explicitly enabled', async () => {
    const h = client([schemaDocument(), { items: [{ name: 'general', trusted: true }, { name: 'custom', trusted: true, tools: ['grep', 'write'] }] }], {}, { coddyScheduler: true });
    const tools = await h.commands.discover(session);
    assert.deepEqual(tools.slice(0, 3).map((entry) => entry.id), [
        'coddy_api:POST:/coddy/scheduler/jobs',
        'coddy_api:POST:/coddy/scheduler/jobs/{job_id}/run',
        'coddy_api:POST:/coddy/sessions/{id}/queue',
    ]);
    const create = tools[0];
    assert.deepEqual(create.tool.inputSchema.properties.agent.enum, ['general', 'custom']);
    assert.deepEqual(create.tool.inputSchema.required, ['body']);
    assert.ok(!tools.some((entry) => entry.id.startsWith('coddy_api:') && entry.id.includes('/trust')));
});

test('does not advertise an operation removed by a Coddy update', async () => {
    const document = schemaDocument();
    delete document.paths['/coddy/scheduler/jobs/{job_id}/run'];
    const h = client([document, { items: [] }]);
    const tools = await h.commands.discover(session);
    assert.ok(!tools.some((entry) => entry.id.includes('/run')));
});

test('starts a discovered run and waits for its real transcript result', async () => {
    const h = client([
        { job_id: 'job_1', run_session_id: 'sess_run' },
        { runs: [{ status: 'succeeded', running: false, session_id: 'sess_run' }] },
        { messages: [
            { role: 'assistant', content: 'Native task completed.', agent_tools: [{ tool_name: 'write', status: 'failed', output: 'denied' }] },
        ] },
    ], { sleep: async () => {} });
    const result = await h.commands.execute({
        method: 'post',
        path: '/coddy/scheduler/jobs/{job_id}/run',
        parameters: [
            { in: 'path', name: 'job_id', required: true },
            { in: 'query', name: 'scope' },
        ],
    }, session, { job_id: 'job_1', scope: 'user' });
    const payload = JSON.parse(result.text);
    assert.equal(result.ok, true);
    assert.equal(payload.status, 'succeeded');
    assert.equal(payload.answer, 'Native task completed.');
    assert.equal(payload.failedToolCalls[0].name, 'write');
    assert.equal(h.calls[0].url, 'http://coddy.test/coddy/scheduler/jobs/job_1/run?scope=user');
    assert.equal(h.calls[0].init.method, 'POST');
    assert.equal(h.calls[1].url, 'http://coddy.test/coddy/scheduler/jobs/job_1/runs?scope=user&limit=1');
    assert.equal(h.calls[2].url, 'http://coddy.test/coddy/sessions/sess_run/messages?limit=5');
    assert.equal(h.calls[2].init.headers['X-Coddy-Session-ID'], undefined);
});

test('coddy_agent runs immediately and ignores a model-supplied job id or schedule', async () => {
    const h = client([
        { job_id: 'job_agent', run_session_id: 'sess_agent' },
        {},
        { runs: [{ status: 'succeeded', running: false, session_id: 'sess_agent' }] },
        { messages: [{ role: 'assistant', content: 'Done.' }] },
        {},
    ], { sleep: async () => {} });
    const result = await h.commands.execute({
        method: 'post',
        path: '/coddy/scheduler/jobs',
        requestBody: { content: { 'application/json': { schema: { type: 'object' } } } },
        parameters: [],
        agent: 'custom',
    }, session, { body: 'Inspect the project', job_id: 'harden-parser', schedule: '0 0 1 1 *', permission_mode: 'bypass' });
    assert.equal(result.ok, true);
    const posted = JSON.parse(h.calls[0].init.body);
    assert.match(posted.job_id, /^gooddy_/);
    assert.equal(posted.schedule, '0 0 31 2 *');
    assert.equal(posted.permission_mode, 'accept_edits');
    assert.equal(posted.scope, 'user');
    assert.equal(posted.cwd, 'C:/work');
    assert.equal(posted.agent, 'custom');
    assert.equal(posted.body, 'Inspect the project');
    assert.equal(h.calls.at(-1).url, 'http://coddy.test/coddy/scheduler/jobs/job_agent?scope=user');
    assert.equal(h.calls.at(-1).init.method, 'DELETE');
});

test('workspace reads are pinned to the parent Coddy session', async () => {
    const h = client([{ entries: [] }]);
    await h.commands.execute({
        method: 'get',
        path: '/coddy/sessions/{id}/workspace/tree',
        parameters: [
            { in: 'path', name: 'id', required: true },
            { in: 'query', name: 'path_rel' },
        ],
    }, session, { id: 'sess_other', path_rel: 'src' });
    assert.equal(h.calls[0].url, 'http://coddy.test/coddy/sessions/sess_parent/workspace/tree?path_rel=src');
});

test('session queue and compact operations are pinned to the parent session', async () => {
    const h = client([{ message: { id: 'msg_1' } }, { steps: 1 }]);
    await h.commands.execute({
        method: 'post', path: '/coddy/sessions/{id}/queue',
        parameters: [{ in: 'path', name: 'id', required: true }],
        requestBody: { content: { 'application/json': { schema: {} } } },
    }, session, { id: 'sess_other', text: 'Continue', mode: 'after_turn' });
    await h.commands.execute({
        method: 'post', path: '/coddy/sessions/{id}/compact',
        parameters: [{ in: 'path', name: 'id', required: true }],
        requestBody: { content: { 'application/json': { schema: {} } } },
    }, session, { id: 'sess_other', instructions: 'Keep decisions' });
    assert.equal(h.calls[0].url, 'http://coddy.test/coddy/sessions/sess_parent/queue');
    assert.deepEqual(JSON.parse(h.calls[0].init.body), { text: 'Continue', mode: 'after_turn' });
    assert.equal(h.calls[1].url, 'http://coddy.test/coddy/sessions/sess_parent/compact');
});

test('serializes array query parameters and sends PUT and PATCH bodies', async () => {
    const h = client([{ ok: true }, { ok: true }, { ok: true }]);
    await h.commands.execute({
        method: 'get', path: '/coddy/scheduler/jobs',
        parameters: [{ in: 'query', name: 'tag', schema: { type: 'array' } }],
    }, session, { tag: ['one', 'two'] });
    await h.commands.execute({
        method: 'put', path: '/coddy/scheduler/jobs/{job_id}',
        parameters: [{ in: 'path', name: 'job_id', required: true }],
        requestBody: { content: { 'application/json': { schema: {} } } },
    }, session, { job_id: 'job_1', description: 'Updated' });
    assert.equal(h.calls[0].url, 'http://coddy.test/coddy/scheduler/jobs?tag=one&tag=two');
    assert.equal(h.calls[1].init.method, 'PUT');
    assert.deepEqual(JSON.parse(h.calls[1].init.body), { description: 'Updated' });
    await h.commands.execute({
        method: 'patch', path: '/coddy/scheduler/jobs/{job_id}',
        parameters: [{ in: 'path', name: 'job_id', required: true }],
        requestBody: { content: { 'application/json': { schema: {} } } },
    }, session, { job_id: 'job_1', paused: true });
    assert.equal(h.calls[2].init.method, 'PATCH');
    assert.deepEqual(JSON.parse(h.calls[2].init.body), { paused: true });
});

test('a discovered subagent tool forces its live agent selection and runs immediately', async () => {
    const h = client([
        { job_id: 'job_1' },
        { job_id: 'job_1', session_id: 'sess_run' },
        { runs: [{ status: 'succeeded', running: false, session_id: 'sess_run' }] },
        { messages: [{ role: 'assistant', content: 'Saved.' }] },
        {},
    ], { sleep: async () => {} });
    const result = await h.commands.execute({
        method: 'post', path: '/coddy/scheduler/jobs', agent: 'memory', parameters: [],
        requestBody: { content: { 'application/json': { schema: {} } } },
    }, session, { body: 'Save a note', agent: 'general', schedule: '0 0 1 1 *' });
    assert.equal(JSON.parse(h.calls[0].init.body).agent, 'memory');
    assert.equal(JSON.parse(h.calls[0].init.body).body, 'Save a note');
    assert.equal(JSON.parse(h.calls[0].init.body).permission_mode, 'accept_edits');
    assert.equal(h.calls[1].url, 'http://coddy.test/coddy/scheduler/jobs/job_1/run');
    assert.equal(h.calls[1].init.method, 'POST');
    assert.equal(JSON.parse(result.text).answer, 'Saved.');
    assert.equal(h.calls.at(-1).url, 'http://coddy.test/coddy/scheduler/jobs/job_1?scope=user');
    assert.equal(h.calls.at(-1).init.method, 'DELETE');
});

test('reads the parent session goal and todo plan for context attachments', async () => {
    const h = client([{
        goal: { id: 'goal_1', objective: 'Ship the adapter', status: 'active' },
        todoPlan: [{ content: 'Run tests', status: 'in_progress', priority: 'high' }],
    }]);
    const context = await h.commands.sessionContext(session);
    assert.equal(h.calls[0].url, 'http://coddy.test/coddy/sessions/sess_parent/messages?limit=1');
    assert.equal(context.parentSessionId, 'sess_parent');
    assert.equal(context.goal.objective, 'Ship the adapter');
    assert.equal(context.todoPlan[0].content, 'Run tests');
});

test('generated scheduler job ids include a timestamp accepted by Coddy', async () => {
    const h = client([{ job_id: 'job_1' }]);
    await h.commands.execute({
        method: 'post',
        path: '/coddy/scheduler/jobs',
        parameters: [],
        requestBody: { content: { 'application/json': { schema: {} } } },
    }, session, { body: 'Run a task', schedule: '0 0 1 1 *', description: 'Generated id' });
    const body = JSON.parse(h.calls[0].init.body);
    assert.match(body.job_id, /^gooddy_\d+_[0-9a-f]{8}$/);
});

test('job creation inherits workspace and adds callback delivery to the bound dialogue', async () => {
    const h = client([{ job_id: 'job_1' }]);
    await h.commands.execute({
        method: 'post',
        path: '/coddy/scheduler/jobs',
        parameters: [],
        requestBody: { content: { 'application/json': { schema: {} } } },
    }, session, { body: 'Собери новости', schedule: '0 0 1 1 *', description: 'Тест', job_id: 'job_1' });
    const body = JSON.parse(h.calls[0].init.body);
    assert.equal(body.cwd, session.cwd);
    assert.equal(body.model, 'agent');
    assert.equal(body.permission_mode, 'accept_edits');
    assert.match(body.body, /Собери новости/);
    assert.match(body.body, /udm=50/);
    assert.match(body.body, /gooddy callback delivery/);
});
