const fs = require('fs');
const path = require('path');
const { spawn } = require('child_process');
const readline = require('readline');
const { RpcPeer } = require('./rpc');

function readJson(file) {
    try {
        return JSON.parse(fs.readFileSync(file, 'utf8'));
    } catch {
        return null;
    }
}

function pathKey(value) {
    const resolved = path.resolve(value);
    return process.platform === 'win32' ? resolved.toLowerCase() : resolved;
}

function trustedProjectServers(home, cwd) {
    const trust = readJson(path.join(home, 'mcp-trust.json'));
    const entries = trust?.workspaces?.[cwd] || trust?.workspaces?.[pathKey(cwd)] || [];
    return new Set(entries.map((entry) => entry?.server).filter(Boolean));
}

function loadMcpConfigs(config, cwd, supplied = []) {
    const merged = new Map();
    const global = readJson(config.mcpConfigPath)?.mcpServers || {};
    for (const [name, value] of Object.entries(global)) {
        if (value && !value.disabled) merged.set(name, { name, ...value });
    }
    if (config.allowProject) {
        const projectFile = path.join(cwd, '.coddy', 'mcp.json');
        const project = readJson(projectFile)?.mcpServers || {};
        const trusted = trustedProjectServers(config.home, cwd);
        for (const [name, value] of Object.entries(project)) {
            if (value && !value.disabled && trusted.has(name)) merged.set(name, { name, ...value });
        }
    }
    for (const server of supplied) {
        if (server?.name && !server.disabled) merged.set(server.name, server);
    }
    return [...merged.values()];
}

function envObject(entries) {
    if (Array.isArray(entries)) return Object.fromEntries(entries.map((entry) => [entry.name, entry.value]));
    return entries && typeof entries === 'object' ? entries : {};
}

function toolText(result) {
    if (typeof result === 'string') return result;
    if (Array.isArray(result?.content)) {
        return result.content.map((item) => {
            if (item?.type === 'text') return item.text || '';
            return JSON.stringify(item);
        }).join('\n');
    }
    return JSON.stringify(result ?? {}, null, 2);
}

function toolPayload(result) {
    if (typeof result === 'string') return { text: result, isError: false };
    return { text: toolText(result), isError: Boolean(result?.isError) };
}

class StdioMcpConnection {
    constructor(server, config, log) {
        this.server = server;
        this.config = config;
        this.log = log;
        this.child = null;
        this.peer = null;
    }

    async connect() {
        if (!this.server.command) throw new Error(this.server.name + ' has no MCP command');
        this.child = spawn(this.server.command, this.server.args || [], {
            cwd: this.server.cwd || process.cwd(),
            env: { ...process.env, ...envObject(this.server.env) },
            stdio: ['pipe', 'pipe', 'pipe'],
            windowsHide: true,
        });
        this.child.stderr?.on('data', (chunk) => this.log(this.server.name + ': ' + String(chunk).trim().slice(-2000)));
        const peer = new RpcPeer({}, (message) => this.child.stdin.write(JSON.stringify(message) + '\n'));
        this.peer = peer;
        const lines = readline.createInterface({ input: this.child.stdout, crlfDelay: Infinity });
        lines.on('line', (line) => peer.handleLine(line));
        this.child.on('error', (error) => peer.close());
        this.child.on('exit', () => peer.close());
        await peer.request('initialize', {
            protocolVersion: '2024-11-05',
            capabilities: {},
            clientInfo: { name: 'gooddy-acp', version: '0.1.0' },
        }, this.config.mcpTimeoutMs);
        peer.notify('notifications/initialized', {});
        return this;
    }

    async listTools() {
        const tools = [];
        let cursor;
        do {
            const result = await this.peer.request('tools/list', cursor ? { cursor } : {}, this.config.mcpTimeoutMs);
            tools.push(...(result?.tools || []));
            cursor = result?.nextCursor;
        } while (cursor);
        return tools;
    }

    async callTool(name, args, signal) {
        const result = await this.peer.request('tools/call', { name, arguments: args || {} }, this.config.mcpTimeoutMs, signal);
        return toolPayload(result);
    }

    async close() {
        this.peer?.close();
        if (this.child && this.child.exitCode === null) this.child.kill();
        this.child = null;
        this.peer = null;
    }
}

class HttpMcpConnection {
    constructor(server, config, fetchImpl = fetch) {
        this.server = server;
        this.config = config;
        this.fetch = fetchImpl;
        this.sessionId = '';
        this.sequence = 0;
    }

    async request(method, params = {}, signal) {
        const headers = {
            Accept: 'application/json, text/event-stream',
            'Content-Type': 'application/json',
            ...envObject(this.server.headers),
        };
        if (this.sessionId) headers['Mcp-Session-Id'] = this.sessionId;
        const response = await this.fetch(this.server.url, {
            method: 'POST',
            headers,
            body: JSON.stringify({ jsonrpc: '2.0', id: ++this.sequence, method, params }),
            signal: AbortSignal.any([
                ...(signal ? [signal] : []),
                AbortSignal.timeout(this.config.mcpTimeoutMs),
            ]),
        });
        this.sessionId = response.headers.get('mcp-session-id') || this.sessionId;
        const text = await response.text();
        if (!response.ok) throw new Error(this.server.name + ' MCP HTTP ' + response.status + ': ' + text.slice(0, 1000));
        let payload = null;
        try {
            payload = JSON.parse(text);
        } catch {
            const data = text.split(/\r?\n/).filter((line) => line.startsWith('data:')).map((line) => line.slice(5).trim());
            for (const item of data) {
                try {
                    const parsed = JSON.parse(item);
                    if (parsed.id === this.sequence) payload = parsed;
                } catch {}
            }
        }
        if (!payload) throw new Error(this.server.name + ' returned an unsupported MCP response');
        if (payload.error) throw new Error(payload.error.message || 'MCP error');
        return payload.result;
    }

    async notify(method, params = {}, signal) {
        const headers = {
            Accept: 'application/json, text/event-stream',
            'Content-Type': 'application/json',
            ...envObject(this.server.headers),
        };
        if (this.sessionId) headers['Mcp-Session-Id'] = this.sessionId;
        const response = await this.fetch(this.server.url, {
            method: 'POST',
            headers,
            body: JSON.stringify({ jsonrpc: '2.0', method, params }),
            signal: AbortSignal.any([
                ...(signal ? [signal] : []),
                AbortSignal.timeout(this.config.mcpTimeoutMs),
            ]),
        });
        this.sessionId = response.headers.get('mcp-session-id') || this.sessionId;
        await response.text();
        if (!response.ok) throw new Error(this.server.name + ' MCP HTTP ' + response.status);
    }

    async connect() {
        if (!this.server.url) throw new Error(this.server.name + ' has no MCP URL');
        await this.request('initialize', {
            protocolVersion: '2024-11-05',
            capabilities: {},
            clientInfo: { name: 'gooddy-acp', version: '0.1.0' },
        });
        await this.notify('notifications/initialized', {});
        return this;
    }

    async listTools() {
        const tools = [];
        let cursor;
        do {
            const result = await this.request('tools/list', cursor ? { cursor } : {});
            tools.push(...(result?.tools || []));
            cursor = result?.nextCursor;
        } while (cursor);
        return tools;
    }

    async callTool(name, args, signal) {
        return toolPayload(await this.request('tools/call', { name, arguments: args || {} }, signal));
    }

    async close() {}
}

class McpManager {
    constructor(config, log = () => {}) {
        this.config = config;
        this.log = log;
        this.connections = [];
        this.tools = new Map();
    }

    async connect(servers) {
        await this.close();
        const failures = [];
        for (const server of servers) {
            let connection;
            try {
                connection = server.command
                    ? new StdioMcpConnection(server, this.config, this.log)
                    : new HttpMcpConnection(server, this.config);
                await connection.connect();
                const tools = await connection.listTools();
                this.connections.push(connection);
                for (const tool of tools) {
                    const id = 'mcp__' + server.name + '__' + tool.name;
                    if (this.tools.size < this.config.maxTools) this.tools.set(id, { id, connection, tool });
                }
            } catch (error) {
                await connection?.close().catch(() => {});
                failures.push(server.name + ': ' + error.message);
            }
        }
        return failures;
    }

    async call(id, args, signal) {
        const entry = this.tools.get(id);
        if (!entry) throw new Error('Unknown MCP tool: ' + id);
        return entry.connection.callTool(entry.tool.name, args, signal);
    }

    async close() {
        await Promise.all(this.connections.map((connection) => connection.close().catch(() => {})));
        this.connections = [];
        this.tools.clear();
    }
}

module.exports = { McpManager, loadMcpConfigs, toolText };
