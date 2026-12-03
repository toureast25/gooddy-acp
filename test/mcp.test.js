const test = require('node:test');
const assert = require('node:assert/strict');
const http = require('http');
const { McpManager } = require('../src/mcp');

const config = {
    home: require('os').tmpdir(),
    mcpConfigPath: '',
    allowProject: false,
    mcpTimeoutMs: 1000,
    maxTools: 80,
};

const stdioServer = String.raw`
const readline = require('readline');
const lines = readline.createInterface({ input: process.stdin });
lines.on('line', (line) => {
    const message = JSON.parse(line);
    if (message.id === undefined) return;
    let result;
    if (message.method === 'initialize') result = { protocolVersion: '2024-11-05', capabilities: { tools: {} }, serverInfo: { name: 'test', version: '1' } };
    else if (message.method === 'tools/list') result = { tools: [{ name: 'echo', description: 'Echo', inputSchema: { type: 'object', required: ['text'], properties: { text: { type: 'string' } } } }] };
    else if (message.method === 'tools/call') result = message.params.arguments.fail
        ? { content: [{ type: 'text', text: 'failed' }], isError: true }
        : { content: [{ type: 'text', text: 'echo: ' + message.params.arguments.text }] };
    else result = {};
    process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: message.id, result }) + '\n');
});
`;

test('MCP stdio initializes, lists tools, calls tools, and closes', async () => {
    const manager = new McpManager(config);
    try {
        const failures = await manager.connect([{ name: 'demo', command: process.execPath, args: ['-e', stdioServer] }]);
        assert.deepEqual(failures, []);
        assert.deepEqual([...manager.tools.keys()], ['mcp__demo__echo']);
        assert.deepEqual(await manager.call('mcp__demo__echo', { text: 'hello' }), { text: 'echo: hello', isError: false });
        assert.deepEqual(await manager.call('mcp__demo__echo', { text: 'bad', fail: true }), { text: 'failed', isError: true });
    } finally {
        await manager.close();
    }
});

async function httpFixture(t, handler) {
    const requests = [];
    const server = http.createServer(async (request, response) => {
        let body = '';
        for await (const chunk of request) body += chunk;
        const message = JSON.parse(body);
        requests.push({ message, headers: request.headers });
        await handler(message, response);
    });
    await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
    t.after(() => new Promise((resolve) => {
        server.closeAllConnections();
        server.close(resolve);
    }));
    return { url: 'http://127.0.0.1:' + server.address().port + '/mcp', requests };
}

function json(response, value, headers = {}) {
    response.writeHead(200, { 'Content-Type': 'application/json', ...headers });
    response.end(JSON.stringify(value));
}

test('MCP HTTP preserves session id and parses JSON and SSE responses', async (t) => {
    const fixture = await httpFixture(t, (message, response) => {
        if (message.id === undefined) return response.writeHead(202).end();
        if (message.method === 'initialize') return json(response, { jsonrpc: '2.0', id: message.id, result: { capabilities: { tools: {} } } }, { 'Mcp-Session-Id': 'session-1' });
        if (message.method === 'tools/list') {
            response.writeHead(200, { 'Content-Type': 'text/event-stream' });
            return response.end('event: message\ndata: ' + JSON.stringify({ jsonrpc: '2.0', id: message.id, result: { tools: [{ name: 'echo', inputSchema: { type: 'object' } }] } }) + '\n\n');
        }
        return json(response, { jsonrpc: '2.0', id: message.id, result: { content: [{ type: 'text', text: 'http ok' }] } });
    });
    const manager = new McpManager(config);
    try {
        const failures = await manager.connect([{ name: 'remote', url: fixture.url }]);
        assert.deepEqual(failures, []);
        assert.deepEqual(await manager.call('mcp__remote__echo', {}), { text: 'http ok', isError: false });
        assert.equal(fixture.requests.length, 4);
        assert.equal(fixture.requests[0].headers['mcp-session-id'], undefined);
        for (const request of fixture.requests.slice(1)) assert.equal(request.headers['mcp-session-id'], 'session-1');
    } finally {
        await manager.close();
    }
});

test('MCP HTTP calls obey the configured timeout', async (t) => {
    const fixture = await httpFixture(t, (message, response) => {
        if (message.id === undefined) return response.writeHead(202).end();
        if (message.method === 'initialize') return json(response, { jsonrpc: '2.0', id: message.id, result: { capabilities: { tools: {} } } });
        if (message.method === 'tools/list') return json(response, { jsonrpc: '2.0', id: message.id, result: { tools: [{ name: 'wait', inputSchema: { type: 'object' } }] } });
    });
    const manager = new McpManager({ ...config, mcpTimeoutMs: 200 });
    try {
        assert.deepEqual(await manager.connect([{ name: 'slow', url: fixture.url }]), []);
        await assert.rejects(manager.call('mcp__slow__wait', {}), (error) => error.name === 'TimeoutError' || error.name === 'AbortError');
    } finally {
        await manager.close();
    }
});
