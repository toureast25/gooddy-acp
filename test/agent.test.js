const test = require('node:test');
const assert = require('node:assert/strict');
const os = require('os');
const fs = require('fs');
const path = require('path');
const { createAgent } = require('../src/agent');
const { CODDY_COMPACTION_INSTRUCTION } = require('../src/compaction');
const { saveChatDialogue, loadChatDialogue } = require('../src/chat-sessions');

function harness(options = {}) {
    const notifications = [];
    const permissions = [];
    const prompts = [];
    const rotations = [];
    const toolCalls = [];
    const responses = [...(options.responses || [])];
    const config = {
        home: os.tmpdir(),
        mcpConfigPath: path.join(os.tmpdir(), 'gooddy-test-no-mcp.json'),
        allowProject: false,
        toolset: 'full',
        maxToolRounds: 4,
        idleCloseMs: 300000,
        compactEnabled: true,
        compactAuto: true,
        contextWindowTokens: 64000,
        compactThresholdPercent: 70,
        compactKeepRecentTurns: 2,
        ...options.config,
    };
    const peer = {
        notify(method, params) { notifications.push({ method, params }); },
        async request(method, params) {
            assert.equal(method, 'session/request_permission');
            permissions.push(params);
            return { outcome: { outcome: 'selected', optionId: options.permission || 'allow' } };
        },
    };
    const browser = {
        async prompt(session, text, onChunk, signal, attachments) {
            if (!session.tabId) session.tabId = 1;
            prompts.push({ text, tabId: session.tabId, attachments, savedUrl: session.savedUrl });
            const response = responses.shift();
            assert.notEqual(response, undefined, 'unexpected browser prompt');
            const answer = typeof response === 'function' ? await response(text, signal, session) : response;
            onChunk?.(answer);
            return answer;
        },
        async rotate(session, seed, onChunk, signal, attachments) {
            rotations.push({ seed, attachments, from: session.tabId });
            session.tabId++;
            return 'Compacted context accepted.';
        },
        async close(session) { options.onClose?.(session); session.tabId = 0; },
        listSessions() { return options.sessions || []; },
        loadDialogue(sessionId) { return options.dialogues?.find((entry) => entry.sessionId === sessionId) || null; },
    };
    const mcp = {
        tools: new Map([['mcp__demo__echo', {
            id: 'mcp__demo__echo',
            tool: { name: 'echo', description: 'Echo text', inputSchema: options.toolSchema || { type: 'object' } },
        }]]),
        async connect() { return []; },
        async call(id, args, signal) {
            toolCalls.push({ id, args, signal });
            options.onMcpCall?.(id, args);
            if (options.mcpWait) {
                options.onMcpStart?.();
                return new Promise((resolve, reject) => {
                    signal.addEventListener('abort', () => reject(Object.assign(new Error('cancelled'), { name: 'AbortError' })), { once: true });
                });
            }
            if (options.mcpError) return { text: 'MCP tool failed', isError: true };
            return 'echo: ' + args.text;
        },
        async close() {},
    };
    let mcpFactories = 0;
    const agent = createAgent({
        config,
        browser,
        mcpFactory() { mcpFactories++; return mcp; },
        coddyFactory() {
            return {
                async discover() { return options.nativeTools || []; },
                async sessionContext() { return options.runtime || {}; },
                async execute(operation, session, args, signal) {
                    toolCalls.push({ id: operation.method + ' ' + operation.path, args, signal });
                    return options.nativeResult || { ok: true, text: 'Coddy task completed' };
                },
            };
        },
    });
    agent.setPeer(peer);
    return { agent, notifications, permissions, prompts, rotations, toolCalls, mcp, mcpFactories: () => mcpFactories };
}

async function newSession(agent, cwd = process.cwd()) {
    const result = await agent.request('session/new', { cwd });
    return result.sessionId;
}

function visibleText(notifications) {
    return notifications
        .filter((item) => item.params.update.sessionUpdate === 'agent_message_chunk')
        .map((item) => item.params.update.content.text)
        .join('');
}

function findAttachment(prompt, name) {
    return prompt.attachments.find((item) => item.name === name);
}

function attachmentJson(prompt, name) {
    const item = findAttachment(prompt, name);
    assert.ok(item, 'missing attachment ' + name);
    return JSON.parse(item.data.toString());
}

function attachmentText(prompt, name) {
    const item = findAttachment(prompt, name);
    assert.ok(item, 'missing attachment ' + name);
    return item.data.toString();
}

test('executes an approved MCP call and feeds the result back to AI Mode', async () => {
    const call = '```gooddy-tools\n{"tool":"mcp__demo__echo","arguments":{"text":"hi"}}\n```';
    const h = harness({ responses: [call, 'Готово.'] });
    const sessionId = await newSession(h.agent);
    const result = await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Вызови echo' }] });
    assert.deepEqual(result, { stopReason: 'end_turn' });
    assert.equal(h.permissions.length, 1);
    assert.equal(h.permissions[0].toolCall.title, 'mcp__demo__echo');
    assert.deepEqual(h.toolCalls, [{ id: 'mcp__demo__echo', args: { text: 'hi' }, signal: h.toolCalls[0].signal }]);
    assert.equal(h.prompts[0].text, 'Вызови echo');
    assert.match(h.prompts[1].text, /Вызови echo/);
    assert.match(h.prompts[1].text, /echo: hi/);
    assert.doesNotMatch(h.prompts[1].text, /\{question\}|\{results\}/);
    assert.match(attachmentJson(h.prompts[0], 'gooddy-tools.json').tools[0].tool, /^mcp__demo__echo$/);
    assert.equal(attachmentJson(h.prompts[1], 'gooddy-tool-results-1.json').results[0].result, 'echo: hi');
    assert.equal(visibleText(h.notifications), 'Готово.');
    assert.ok(h.notifications.some((item) => item.params.update.sessionUpdate === 'tool_call_update' && item.params.update.status === 'completed'));
});

test('a saved prompt without placeholders still receives the tool results', async (t) => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-old-prompt-'));
    t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
    const file = path.join(dir, 'prompts.json');
    fs.writeFileSync(file, JSON.stringify({ prompts: { toolResults: 'OLD RESULTS PROMPT' } }));

    const call = '```gooddy-tools\n{"tool":"mcp__demo__echo","arguments":{"text":"hi"}}\n```';
    const h = harness({ config: { promptsConfigPath: file }, responses: [call, 'Готово.'] });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Вызови echo' }] });

    assert.match(h.prompts[1].text, /OLD RESULTS PROMPT/);
    assert.match(h.prompts[1].text, /Вызови echo/);
    assert.match(h.prompts[1].text, /echo: hi/);
});

test('per-mode MCP allowlist hides MCP tools that are not named', async (t) => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-mode-mcp-'));
    t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
    const file = path.join(dir, 'modes.json');
    const tools = ['read', 'grep', 'write', 'run_command', 'memory', 'plan', 'question'];
    fs.writeFileSync(file, JSON.stringify({ modes: { agent: { tools, mcp: ['v8help__*'] } } }));

    const h = harness({ config: { modesConfigPath: file }, responses: ['Готово.'] });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Проверь' }] });
    const manifest = attachmentJson(h.prompts[0], 'gooddy-tools.json');
    assert.equal(manifest.tools.some((item) => item.tool === 'mcp__demo__echo'), false);
});

test('per-mode MCP names accept the server__tool spelling and a disabled mcp skips discovery', async (t) => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-mode-mcp-'));
    t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
    const file = path.join(dir, 'modes.json');
    const tools = ['read', 'grep', 'write', 'run_command', 'memory', 'plan', 'question'];

    fs.writeFileSync(file, JSON.stringify({ modes: { agent: { tools, mcp: ['demo__echo'] } } }));
    const enabled = harness({ config: { modesConfigPath: file }, responses: ['Готово.'] });
    const first = await newSession(enabled.agent);
    await enabled.agent.request('session/prompt', { sessionId: first, prompt: [{ type: 'text', text: 'Проверь' }] });
    assert.ok(attachmentJson(enabled.prompts[0], 'gooddy-tools.json').tools.some((item) => item.tool === 'mcp__demo__echo'));

    fs.writeFileSync(file, JSON.stringify({ modes: { agent: { tools, mcp: false } } }));
    const disabled = harness({ config: { modesConfigPath: file }, responses: ['Готово.'] });
    const second = await newSession(disabled.agent);
    await disabled.agent.request('session/prompt', { sessionId: second, prompt: [{ type: 'text', text: 'Проверь' }] });
    assert.equal(attachmentJson(disabled.prompts[0], 'gooddy-tools.json').tools.some((item) => item.tool === 'mcp__demo__echo'), false);
    assert.equal(disabled.mcpFactories(), 0);
});

test('advertises and executes only dynamically discovered Coddy operations', async () => {
    const nativeTools = [{
        id: 'coddy_api:POST:/coddy/scheduler/jobs',
        operation: { method: 'post', path: '/coddy/scheduler/jobs', parameters: [] },
        tool: {
            name: 'Coddy native agent',
            description: 'Discovered from the live API',
            inputSchema: { type: 'object', required: ['body'], properties: { body: { type: 'string' } } },
        },
    }];
    const call = '```gooddy-tools\n{"tool":"coddy_api:POST:/coddy/scheduler/jobs","arguments":{"body":"Найди и исправь ошибку"}}\n```';
    const h = harness({ nativeTools, responses: [call, 'Готово.'] });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Исправь код' }] });
    assert.equal(h.permissions.length, 1);
    assert.equal(h.permissions[0].toolCall.title, nativeTools[0].id);
    assert.equal(h.toolCalls.length, 1);
    assert.equal(h.toolCalls[0].id, 'post /coddy/scheduler/jobs');
    assert.equal(h.prompts[0].text, 'Исправь код');
    assert.match(h.prompts[1].text, /Исправь код/);
    assert.match(h.prompts[1].text, /Coddy task completed/);
    assert.equal(attachmentJson(h.prompts[0], 'gooddy-tools.json').tools.find((item) => item.tool === nativeTools[0].id).description, 'Discovered from the live API');
    assert.equal(attachmentJson(h.prompts[1], 'gooddy-tool-results-1.json').results[0].result, 'Coddy task completed');
});

test('a rejected permission does not execute a discovered Coddy operation', async () => {
    const nativeTools = [{
        id: 'coddy_api:POST:/coddy/scheduler/jobs',
        operation: { method: 'post', path: '/coddy/scheduler/jobs', parameters: [] },
        tool: { name: 'Coddy native agent', inputSchema: { type: 'object' } },
    }];
    const call = '```gooddy-tools\n{"tool":"coddy_api:POST:/coddy/scheduler/jobs","arguments":{}}\n```';
    const h = harness({ nativeTools, permission: 'reject', responses: [call, 'Отменено.'] });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Исправь код' }] });
    assert.equal(h.toolCalls.length, 0);
    assert.equal(attachmentJson(h.prompts[1], 'gooddy-tool-results-1.json').results[0].result, 'Tool call was rejected by the user.');
});

test('a rejected permission does not execute the MCP tool', async () => {
    const call = '```gooddy-tools\n{"tool":"mcp__demo__echo","arguments":{"text":"hi"}}\n```';
    const h = harness({ permission: 'reject', responses: [call, 'Хорошо, без инструмента.'] });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Вызови echo' }] });
    assert.equal(h.toolCalls.length, 0);
    assert.equal(attachmentJson(h.prompts[1], 'gooddy-tool-results-1.json').results[0].result, 'Tool call was rejected by the user.');
    assert.ok(h.notifications.some((item) => item.params.update.sessionUpdate === 'tool_call_update' && item.params.update.status === 'failed'));
});

test('malformed tool JSON is returned to AI Mode for repair', async () => {
    const valid = '```gooddy-tools\n{"tool":"mcp__demo__echo","arguments":{"text":"hi"}}\n```';
    const h = harness({ responses: ['```gooddy-tools\nnot-json\n```', valid, 'Исправлено.'] });
    const sessionId = await newSession(h.agent);
    const result = await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Вызови echo' }] });
    assert.equal(result.stopReason, 'end_turn');
    assert.match(h.prompts[1].text, /Вызови echo/);
    assert.match(h.prompts[1].text, /invalid tool protocol/);
    assert.match(attachmentJson(h.prompts[1], 'gooddy-tool-results-1.json').results[0].result, /invalid tool protocol/);
    assert.ok(findAttachment(h.prompts[0], 'gooddy-tools.json'));
    assert.equal(h.toolCalls.length, 1);
});

test('schema-invalid arguments are rejected before permission and execution', async () => {
    const call = '```gooddy-tools\n{"tool":"mcp__demo__echo","arguments":{}}\n```';
    const h = harness({
        toolSchema: { type: 'object', required: ['text'], properties: { text: { type: 'string' } } },
        responses: [call, 'Нужен текст.'],
    });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Вызови echo' }] });
    assert.equal(h.permissions.length, 0);
    assert.equal(h.toolCalls.length, 0);
    assert.match(attachmentJson(h.prompts[1], 'gooddy-tool-results-1.json').results[0].result, /arguments.text is required/);
});

test('MCP isError results are failed tool calls and are fed back to AI Mode', async () => {
    const call = '```gooddy-tools\n{"tool":"mcp__demo__echo","arguments":{"text":"hi"}}\n```';
    const h = harness({ mcpError: true, responses: [call, 'Инструмент сообщил об ошибке.'] });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Вызови echo' }] });
    assert.equal(attachmentJson(h.prompts[1], 'gooddy-tool-results-1.json').results[0].result, 'MCP tool failed');
    assert.ok(h.notifications.some((item) => item.params.update.sessionUpdate === 'tool_call_update' && item.params.update.status === 'failed'));
});

test('plan and ask modes refuse tools outside the configured mode list', async () => {
    for (const mode of ['plan', 'ask']) {
        const call = '```gooddy-tools\n{"tool":"mcp__demo__echo","arguments":{"text":"hi"}}\n```';
        const h = harness({ responses: [call] });
        const sessionId = await newSession(h.agent);
        await h.agent.request('session/set_mode', { sessionId, modeId: mode });
        const result = await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Проверь' }] });
        assert.equal(result.stopReason, 'agent_refused');
        assert.equal(h.mcpFactories(), 0);
        assert.equal(h.permissions.length, 0);
        assert.equal(h.toolCalls.length, 0);
    }
});

test('Coddy turn_context metadata is not forwarded to Google', async () => {
    const h = harness({ responses: ['Готово.'] });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', {
        sessionId,
        prompt: [{ type: 'text', text: 'Ответь кратко.\n\n<turn_context>\nRuntime state refreshed by Coddy.\nCurrent UTC time: 2026-11-30\n</turn_context>' }],
    });
    assert.ok(h.prompts[0].text.startsWith('Ответь кратко.'));
    assert.doesNotMatch(h.prompts[0].text, /turn_context|Runtime state refreshed/);
});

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

test('Coddy compacted history is attached as a file instead of the prompt text', async () => {
    const h = harness({ responses: ['Готово.'] });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: CODDY_HISTORY }] });
    assert.equal(h.prompts[0].text, 'на чем мы остановились?');
    assert.match(attachmentText(h.prompts[0], 'coddy-conversation.md'), /## User\nghbdtn/);
    assert.doesNotMatch(h.prompts[0].text, /The conversation so far/);
});

test('GOODDY_HISTORY=2 drops the compacted transcript and keeps the message', async () => {
    const h = harness({ responses: ['Готово.'], config: { historyMode: 'drop' } });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: CODDY_HISTORY }] });
    assert.equal(h.prompts[0].text, 'на чем мы остановились?');
    assert.equal(findAttachment(h.prompts[0], 'coddy-conversation.md'), undefined);
});

test('a compacted transcript longer than the prompt limit is still accepted', async () => {
    const long = CODDY_HISTORY.replace('ghbdtn', 'x'.repeat(9000));
    assert.ok(long.length > 8192);
    const h = harness({ responses: ['Готово.'] });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: long }] });
    assert.equal(h.prompts[0].text, 'на чем мы остановились?');
    assert.ok(findAttachment(h.prompts[0], 'coddy-conversation.md').data.length > 8192);
});

test('a new ACP session continues the Google dialogue of its Coddy chat', async (t) => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-chat-restore-'));
    t.after(() => fs.rmSync(home, { recursive: true, force: true }));
    const cwd = process.cwd();
    const chatDir = path.join(home, 'sessions', 'sess_restore');
    fs.mkdirSync(chatDir, { recursive: true });
    fs.writeFileSync(path.join(chatDir, 'session.json'), JSON.stringify({ id: 'sess_restore', cwd, updatedAt: new Date().toISOString() }));
    fs.writeFileSync(path.join(chatDir, 'messages.json'), JSON.stringify([{ role: 'user', content: 'продолжим' }]));
    const url = 'https://www.google.com/search?udm=50&q=restored-chat';
    saveChatDialogue(home, 'sess_restore', url, 'Restored');
    const h = harness({ responses: ['Готово.'], config: { home } });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'продолжим' }] });
    assert.equal(h.prompts[0].savedUrl, url);
    assert.equal(loadChatDialogue(home, 'sess_restore').url, url);
});

test('pictures from the Google answer reach Coddy as a Markdown image link', async () => {
    const h = harness({ responses: [
        (text, signal, session) => {
            session.answerImages = [{ mimeType: 'image/jpeg', data: Buffer.from('jpeg-bytes').toString('base64'), alt: 'drawing' }];
            return 'Вот картинка.';
        },
        () => 'Второй ответ.',
    ] });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Нарисуй кота' }] });
    const text = visibleText(h.notifications);
    const link = /!\[drawing\]\((http:\/\/127\.0\.0\.1:\d+\/gooddy-images\/[a-f0-9]{32}\.jpg)\)/.exec(text);
    assert.ok(link, 'the answer carries an image link');
    const response = await fetch(link[1]);
    assert.equal(response.status, 200);
    assert.equal(response.headers.get('content-type'), 'image/jpeg');
    assert.equal(Buffer.from(await response.arrayBuffer()).toString(), 'jpeg-bytes');
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Спасибо' }] });
    assert.equal((visibleText(h.notifications).match(/!\[drawing\]/g) || []).length, 1);
    await h.agent.dispose();
});

test('idle browser tabs close without deleting the saved session', async () => {    const closed = [];
    const h = harness({ responses: ['Готово.'], config: { idleCloseMs: 20 }, onClose: (session) => closed.push(session.id) });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Привет' }] });
    await new Promise((resolve) => setTimeout(resolve, 60));
    assert.deepEqual(closed, [sessionId]);
    const loaded = await h.agent.request('session/load', { sessionId, cwd: process.cwd() });
    assert.equal(loaded.sessionId, sessionId);
    await h.agent.dispose();
});

test('session close and dispose clear idle timers and close the browser once', async () => {
    const closed = [];
    const h = harness({ responses: ['Готово.'], config: { idleCloseMs: 20 }, onClose: (session) => closed.push(session.id) });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Привет' }] });
    await h.agent.request('session/close', { sessionId });
    await h.agent.dispose();
    await new Promise((resolve) => setTimeout(resolve, 60));
    assert.deepEqual(closed, [sessionId]);
});

test('idle timeout never closes a tab while its prompt is active', async () => {
    const closed = [];
    let finish;
    let started;
    const promptStarted = new Promise((resolve) => { started = resolve; });
    const h = harness({
        config: { idleCloseMs: 10 },
        responses: [() => {
            started();
            return new Promise((resolve) => { finish = resolve; });
        }, 'Готово.'],
        onClose: (session) => closed.push(session.id),
    });
    const sessionId = await newSession(h.agent);
    const pending = h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Долгий запрос' }] });
    await promptStarted;
    await new Promise((resolve) => setTimeout(resolve, 40));
    assert.deepEqual(closed, []);
    finish('Первый ответ.');
    await pending;
    await new Promise((resolve) => setTimeout(resolve, 40));
    assert.deepEqual(closed, [sessionId]);
    await h.agent.dispose();
});

test('a failed idle close keeps the tab bound for the next prompt', async () => {
    let closeAttempts = 0;
    const h = harness({
        responses: ['Первый ответ.', 'Второй ответ.'],
        config: { idleCloseMs: 10 },
        onClose: () => {
            closeAttempts++;
            if (closeAttempts === 1) throw new Error('Chrome is temporarily unavailable');
        },
    });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Первый' }] });
    await new Promise((resolve) => setTimeout(resolve, 40));
    assert.equal(closeAttempts, 1);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Второй' }] });
    assert.equal(h.prompts[1].tabId, h.prompts[0].tabId);
    await h.agent.dispose();
    assert.equal(closeAttempts, 2);
});

test('/compact uses Coddy instruction and continues in a new dialogue', async () => {
    const summary = 'Цель: написать модуль.\nГотово: каркас.\nДалее: тесты.';
    const h = harness({ responses: ['Каркас готов.', summary, 'Продолжаю с новым диалогом.'] });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Напиши модуль' }] });
    const result = await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: '/compact' }] });
    assert.deepEqual(result, { stopReason: 'end_turn' });
    assert.equal(h.prompts[1].text, '/compact');
    assert.ok(attachmentText(h.prompts[1], 'coddy-compaction-instruction.md').includes(CODDY_COMPACTION_INSTRUCTION));
    assert.equal(h.rotations.length, 1);
    const handoff = attachmentText(h.rotations[0], 'coddy-compacted-context.md');
    assert.match(handoff, /Цель: написать модуль/);
    assert.match(handoff, /User:\nНапиши модуль/);
    assert.match(handoff, /Assistant:\nКаркас готов/);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Продолжай' }] });
    assert.equal(h.prompts[2].tabId, 2);
    assert.match(visibleText(h.notifications), /Контекст сжат/);
});

test('automatic compaction runs before the next over-budget prompt', async () => {
    const h = harness({
        config: { contextWindowTokens: 100, compactThresholdPercent: 70 },
        responses: ['y'.repeat(150), 'Краткая сводка.', 'Ответ после сжатия.'],
    });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'x'.repeat(150) }] });
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Следующий вопрос' }] });
    assert.equal(h.rotations.length, 1);
    assert.equal(h.prompts[1].text, '/compact');
    assert.match(attachmentText(h.prompts[1], 'coddy-compaction-instruction.md'), /Compact the current dialogue/);
    assert.ok(h.prompts[2].text.startsWith('Следующий вопрос'));
    assert.equal(h.prompts[2].tabId, 2);
});

test('workspace text resources reach AI Mode as file attachments', async (t) => {
    const cwd = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-agent-files-'));
    t.after(() => fs.rmSync(cwd, { recursive: true, force: true }));
    fs.writeFileSync(path.join(cwd, 'requirements.md'), 'Use Node.js 24.');
    const h = harness({ responses: ['Требования прочитаны.'] });
    const sessionId = await newSession(h.agent, cwd);
    await h.agent.request('session/prompt', {
        sessionId,
        prompt: [
            { type: 'text', text: 'Проверь требования' },
            { type: 'resource_link', uri: path.join(cwd, 'requirements.md') },
        ],
    });
    assert.ok(h.prompts[0].text.startsWith('Проверь требования'));
    assert.equal(findAttachment(h.prompts[0], 'requirements.md').data.toString(), 'Use Node.js 24.');
});

test('binary attachments reach the browser only on the first tool round', async (t) => {
    const cwd = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-agent-images-'));
    t.after(() => fs.rmSync(cwd, { recursive: true, force: true }));
    const image = Buffer.from([137, 80, 78, 71]);
    const call = '```gooddy-tools\n{"tool":"mcp__demo__echo","arguments":{"text":"hi"}}\n```';
    const h = harness({ responses: [call, 'Готово.'] });
    const sessionId = await newSession(h.agent, cwd);
    await h.agent.request('session/prompt', {
        sessionId,
        prompt: [
            { type: 'text', text: 'Посмотри изображение' },
            { type: 'image', mimeType: 'image/png', data: image.toString('base64') },
        ],
    });
    assert.deepEqual(findAttachment(h.prompts[0], 'image-1.png').data, image);
    assert.equal(findAttachment(h.prompts[0], 'image-1.png').mimeType, 'image/png');
    assert.equal(findAttachment(h.prompts[1], 'image-1.png'), undefined);
    assert.deepEqual(h.prompts[1].attachments.map((item) => item.name), ['gooddy-tool-results-1.json']);
});

test('an attachment-only prompt is rejected before contacting the browser', async () => {
    const h = harness({ responses: [] });
    const sessionId = await newSession(h.agent);
    await assert.rejects(h.agent.request('session/prompt', {
        sessionId,
        prompt: [{ type: 'image', mimeType: 'image/png', data: Buffer.from([1, 2, 3]).toString('base64') }],
    }), (error) => error.code === -32602 && /no text/.test(error.message));
    assert.equal(h.prompts.length, 0);
});

test('/sessions lists bindings without contacting Google or executing tools', async () => {
    const h = harness({
        responses: [],
        sessions: [{ sessionId: 'gooddy_saved', title: 'Saved', url: 'https://google.com/aimode?q=saved' }],
    });
    const sessionId = await newSession(h.agent);
    assert.deepEqual(await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: '/sessions' }] }), { stopReason: 'end_turn' });
    assert.equal(h.prompts.length, 0);
    assert.equal(h.mcpFactories(), 0);
    assert.match(visibleText(h.notifications), /gooddy_saved \| Saved/);
});

test('session/load restores only the dialogue mapped to that session', async () => {
    const url = 'https://google.com/aimode?q=owned';
    const h = harness({ responses: ['Restored.'], dialogues: [{ sessionId: 'gooddy_saved', title: 'Saved', url }] });
    const loaded = await h.agent.request('session/load', { sessionId: 'gooddy_saved', cwd: process.cwd() });
    assert.equal(loaded.sessionId, 'gooddy_saved');
    assert.equal(loaded.configOptions[0].currentValue, 'google-ai-mode');
    await h.agent.request('session/prompt', { sessionId: loaded.sessionId, prompt: [{ type: 'text', text: 'Continue' }] });
    assert.equal(h.prompts[0].savedUrl, url);
});

test('a long tool call shows a progress heartbeat', async () => {
    let started;
    const didStart = new Promise((resolve) => { started = resolve; });
    const call = '```gooddy-tools\n{"tool":"mcp__demo__echo","arguments":{"text":"hi"}}\n```';
    const h = harness({ responses: [call], mcpWait: true, onMcpStart: started, config: { toolHeartbeatMs: 10 } });
    const sessionId = await newSession(h.agent);
    const pending = h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'эхо' }] });
    await didStart;
    await new Promise((resolve) => setTimeout(resolve, 80));
    await h.agent.notification({ method: 'session/cancel', params: { sessionId } });
    assert.deepEqual(await pending, { stopReason: 'cancelled' });
    const progress = h.notifications.filter((item) => item.params.update.sessionUpdate === 'tool_call_update' && item.params.update.status === 'in_progress');
    assert.ok(progress.length >= 2);
    assert.ok(progress.some((item) => JSON.stringify(item.params.update.content).includes('⏳')));
    assert.ok(!h.notifications.some((item) => item.params.update.sessionUpdate === 'agent_thought_chunk'));
});

test('session cancellation aborts a running MCP call without sending a follow-up', async () => {
    let started;
    const didStart = new Promise((resolve) => { started = resolve; });
    const call = '```gooddy-tools\n{"tool":"mcp__demo__echo","arguments":{"text":"hi"}}\n```';
    const h = harness({ responses: [call], mcpWait: true, onMcpStart: started });
    const sessionId = await newSession(h.agent);
    const pending = h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Вызови echo' }] });
    await didStart;
    await h.agent.notification({ method: 'session/cancel', params: { sessionId } });
    assert.deepEqual(await pending, { stopReason: 'cancelled' });
    assert.equal(h.prompts.length, 1);
});

test('session cancellation aborts a running browser prompt', async () => {
    let started;
    const didStart = new Promise((resolve) => { started = resolve; });
    const h = harness({
        responses: [async (text, signal) => {
            started();
            return new Promise((resolve, reject) => {
                signal.addEventListener('abort', () => reject(Object.assign(new Error('cancelled'), { name: 'AbortError' })), { once: true });
            });
        }],
    });
    const sessionId = await newSession(h.agent);
    const pending = h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Долгий запрос' }] });
    await didStart;
    await h.agent.notification({ method: 'session/cancel', params: { sessionId } });
    assert.deepEqual(await pending, { stopReason: 'cancelled' });
});

test('tool manifest keeps complete MCP and discovered Coddy schemas out of the textbox', async () => {
    const inputSchema = {
        type: 'object',
        required: ['body'],
        additionalProperties: false,
        properties: {
            body: { type: 'string', minLength: 3 },
            options: {
                type: 'object',
                properties: {
                    mode: { type: 'string', enum: ['fast', 'careful'] },
                    paths: { type: 'array', items: { type: 'string' } },
                },
            },
        },
    };
    const nativeTools = [{
        id: 'coddy_api:POST:/coddy/scheduler/jobs',
        operation: { method: 'post', path: '/coddy/scheduler/jobs', parameters: [] },
        tool: { name: 'Coddy native agent', description: 'Live schema', inputSchema },
    }];
    const h = harness({ nativeTools, responses: ['Готово.'] });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Исправь код' }] });
    const manifest = attachmentJson(h.prompts[0], 'gooddy-tools.json');
    assert.equal(h.prompts[0].text, 'Исправь код');
    assert.deepEqual(manifest.tools.find((item) => item.tool === nativeTools[0].id).inputSchema, inputSchema);
    assert.deepEqual(manifest.tools.find((item) => item.tool === 'mcp__demo__echo').inputSchema, { type: 'object' });
});

test('oversized Google prompts are rejected before MCP or browser access', async () => {
    const h = harness({ config: { googlePromptMaxChars: 10 }, responses: [] });
    const sessionId = await newSession(h.agent);
    await assert.rejects(h.agent.request('session/prompt', {
        sessionId,
        prompt: [{ type: 'text', text: '12345678901' }],
    }), (error) => error.code === -32602 && /10-character limit/.test(error.message));
    assert.equal(h.prompts.length, 0);
    assert.equal(h.mcpFactories(), 0);
});

test('unchanged context files are not uploaded again on the next user prompt', async () => {
    const h = harness({ responses: ['Первый ответ.', 'Второй ответ.'] });
    const sessionId = await newSession(h.agent);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Первый вопрос' }] });
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Второй вопрос' }] });
    assert.ok(findAttachment(h.prompts[0], 'gooddy-tools.json'));
    assert.equal(findAttachment(h.prompts[1], 'gooddy-tools.json'), undefined);
    assert.equal(h.prompts[1].text, 'Второй вопрос');
});

test('project memory, design plans, goals and todo plans are attached as JSON and Markdown', async (t) => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-context-home-'));
    const cwd = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-context-cwd-'));
    t.after(() => {
        fs.rmSync(home, { recursive: true, force: true });
        fs.rmSync(cwd, { recursive: true, force: true });
    });
    fs.mkdirSync(path.join(cwd, '.coddy', 'memory', 'architecture'), { recursive: true });
    fs.writeFileSync(path.join(cwd, '.coddy', 'memory', 'architecture', 'rule.md'), 'Use the existing browser session.');
    const plans = path.join(home, 'sessions', 'sess_test', 'plans');
    fs.mkdirSync(plans, { recursive: true });
    fs.writeFileSync(path.join(plans, 'browser.plan.md'), '# Browser plan\n1. Inspect the dialogue.');
    const runtime = {
        parentSessionId: 'sess_test',
        goal: { id: 'goal_1', objective: 'Verify AI Mode', status: 'active' },
        todoPlan: [{ content: 'Attach context', status: 'completed', priority: 'high' }],
    };
    const h = harness({ config: { home }, runtime, responses: ['Контекст прочитан.'] });
    const sessionId = await newSession(h.agent, cwd);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Проверь проект' }] });
    assert.equal(h.prompts[0].text, 'Проверь проект');
    assert.match(attachmentText(h.prompts[0], 'coddy-project-context.md'), /Use the existing browser session/);
    assert.match(attachmentText(h.prompts[0], 'coddy-plan-browser.plan.md'), /Inspect the dialogue/);
    const state = attachmentJson(h.prompts[0], 'coddy-session-state.json');
    assert.equal(state.goal.objective, 'Verify AI Mode');
    assert.equal(state.todoPlan[0].content, 'Attach context');
    assert.deepEqual(state.planFiles, ['browser.plan.md']);
});

test('memory changed by a tool call is attached again without repeating the unchanged tool catalog', async (t) => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-memory-home-'));
    const cwd = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-memory-cwd-'));
    t.after(() => {
        fs.rmSync(home, { recursive: true, force: true });
        fs.rmSync(cwd, { recursive: true, force: true });
    });
    fs.mkdirSync(path.join(cwd, '.coddy', 'memory'), { recursive: true });
    const call = '```gooddy-tools\n{"tool":"mcp__demo__echo","arguments":{"text":"save"}}\n```';
    const h = harness({
        config: { home },
        responses: [call, 'Память обновлена.'],
        onMcpCall() {
            fs.writeFileSync(path.join(cwd, '.coddy', 'memory', 'result.md'), 'The tool result is durable.');
        },
    });
    const sessionId = await newSession(h.agent, cwd);
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Сохрани результат' }] });
    assert.equal(findAttachment(h.prompts[0], 'coddy-project-context.md'), undefined);
    assert.match(attachmentText(h.prompts[1], 'coddy-project-context.md'), /The tool result is durable/);
    assert.equal(findAttachment(h.prompts[1], 'gooddy-tools.json'), undefined);
    assert.equal(attachmentJson(h.prompts[1], 'gooddy-tool-results-1.json').results[0].result, 'echo: save');
});

test('plan and ask modes receive project context and their configured tool catalog', async (t) => {
    const cwd = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-ask-context-'));
    t.after(() => fs.rmSync(cwd, { recursive: true, force: true }));
    fs.mkdirSync(path.join(cwd, '.coddy', 'memory'), { recursive: true });
    fs.writeFileSync(path.join(cwd, '.coddy', 'memory', 'note.md'), 'Read-only project note.');
    const h = harness({ responses: ['Прочитано.'] });
    const sessionId = await newSession(h.agent, cwd);
    await h.agent.request('session/set_mode', { sessionId, modeId: 'ask' });
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Что в проекте?' }] });
    assert.equal(h.prompts[0].text, 'Что в проекте?');
    assert.match(attachmentText(h.prompts[0], 'coddy-project-context.md'), /Read-only project note/);
    const manifest = attachmentJson(h.prompts[0], 'gooddy-tools.json');
    assert.deepEqual(manifest.tools.map((item) => item.tool), ['read', 'glob', 'grep', 'print_tree', 'question']);
    assert.equal(h.mcpFactories(), 0);
});

test('tool results fall back to prompt text when Google has no Add files button', async () => {
    const call = '```gooddy-tools\n{"tool":"mcp__demo__echo","arguments":{"text":"hi"}}\n```';
    const failUpload = () => { throw new Error('Google AI Mode exposes no Add files button. Attach the file manually in the shared tab.'); };
    const h = harness({ responses: [call, failUpload, 'Готово.'] });
    const sessionId = await newSession(h.agent);
    const result = await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Вызови echo' }] });
    assert.deepEqual(result, { stopReason: 'end_turn' });
    assert.equal(h.prompts.length, 3);
    assert.deepEqual(h.prompts[2].attachments, []);
    assert.match(h.prompts[2].text, /echo: hi/);
    assert.equal(visibleText(h.notifications), 'Готово.');
});

test('oversized tool results are not inlined on upload failure', async () => {
    const call = '```gooddy-tools\n{"tool":"mcp__demo__echo","arguments":{"text":"hi"}}\n```';
    const failUpload = () => { throw new Error('Google AI Mode exposes no Add files button. Attach the file manually in the shared tab.'); };
    const h = harness({ config: { googlePromptMaxChars: 40 }, responses: [call, failUpload] });
    const sessionId = await newSession(h.agent);
    await assert.rejects(h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'echo' }] }), /Add files button/);
});

test('basic toolset advertises the native tools and executes read natively', async () => {
    const cwd = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-basic-session-'));
    fs.writeFileSync(path.join(cwd, 'demo.txt'), 'alpha\nbeta\n');
    const call = '```gooddy-tools\n{"tool":"read","arguments":{"path":"demo.txt"}}\n```';
    const h = harness({ config: { toolset: 'basic' }, responses: [call, 'Готово.'] });
    const sessionId = await newSession(h.agent, cwd);
    const result = await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Прочитай demo.txt' }] });
    assert.deepEqual(result, { stopReason: 'end_turn' });
    const manifest = attachmentJson(h.prompts[0], 'gooddy-tools.json');
    assert.deepEqual(manifest.tools.map((item) => item.tool), ['read', 'glob', 'grep', 'print_tree', 'write', 'run_command', 'memory', 'plan', 'question']);
    assert.equal(h.mcpFactories(), 0);
    assert.equal(h.permissions[0].toolCall.title, 'read');
    assert.equal(h.permissions[0].toolCall.kind, 'read');
    const results = attachmentJson(h.prompts[1], 'gooddy-tool-results-1.json');
    assert.equal(results.results[0].ok, true);
    assert.equal(results.results[0].result, '1: alpha\n2: beta');
    assert.ok(h.notifications.some((item) => item.params.update.sessionUpdate === 'tool_call_update' && item.params.update.status === 'completed'));
    assert.equal(visibleText(h.notifications), 'Готово.');
});

test('retries a rejected Google submission in a fresh tab', async () => {
    const h = harness({
        config: { toolset: 'basic' },
        responses: [() => {
            throw new Error('Google did not accept the programmatic submission: the query did not leave the input and no AI Mode turn started.');
        }],
    });
    const sessionId = await newSession(h.agent, os.tmpdir());
    await h.agent.request('session/prompt', { sessionId, prompt: [{ type: 'text', text: 'Ответь' }] });
    assert.equal(h.prompts.length, 1);
    assert.equal(h.rotations.length, 1);
    assert.equal(h.rotations[0].seed, 'Ответь');
});
