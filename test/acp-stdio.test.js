const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { spawn } = require('child_process');
const readline = require('readline');
const { RpcPeer } = require('../src/rpc');

test('the ACP process exits when its client closes stdin', async () => {
    const script = `const { stdioPeer } = require(${JSON.stringify(path.join(__dirname, '..', 'src', 'rpc.js'))}); stdioPeer({ request() { return null; }, dispose() {} });`;
    const child = spawn(process.execPath, ['-e', script], { stdio: ['pipe', 'pipe', 'inherit'], windowsHide: true });
    const exited = new Promise((resolve) => child.once('exit', (code, signal) => resolve({ code, signal })));
    child.stdin.end();
    const result = await Promise.race([
        exited,
        new Promise((resolve) => setTimeout(() => resolve({ timeout: true }), 5000)),
    ]);
    if (result.timeout) child.kill();
    assert.deepEqual(result, { code: 0, signal: null });
});

test('ACP stdio process initializes, registers a session, advertises compact, and closes', async (t) => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-acp-stdio-'));
    t.after(() => fs.rmSync(home, { recursive: true, force: true }));
    const child = spawn(process.execPath, [path.join(__dirname, '..', 'bin', 'gooddy-acp.js'), 'acp'], {
        env: { ...process.env, CODDY_HOME: home, GOODDY_CODDY_TOKEN: 'test-token' },
        stdio: ['pipe', 'pipe', 'pipe'],
        windowsHide: true,
    });
    let stderr = '';
    child.stderr.on('data', (chunk) => { stderr += chunk; });
    const exited = new Promise((resolve) => child.once('exit', resolve));
    t.after(async () => {
        child.stdin.end();
        const timer = setTimeout(() => child.kill(), 2000);
        await exited;
        clearTimeout(timer);
    });
    const notifications = [];
    const peer = new RpcPeer({
        notification(message) { notifications.push(message); },
    }, (message) => child.stdin.write(JSON.stringify(message) + '\n'));
    const lines = readline.createInterface({ input: child.stdout, crlfDelay: Infinity });
    lines.on('line', (line) => peer.handleLine(line));
    child.on('error', () => peer.close());
    child.on('exit', () => peer.close());
    try {
        const initialized = await peer.request('initialize', { protocolVersion: 1, clientCapabilities: {} }, 5000);
        assert.equal(initialized.agentInfo.name, 'gooddy-acp');
        assert.equal(initialized.agentCapabilities.promptCapabilities.image, true);
        const session = await peer.request('session/new', { cwd: home, mcpServers: [] }, 5000);
        assert.match(session.sessionId, /^gooddy_/);
        assert.deepEqual(await peer.request('session/set_mode', { sessionId: session.sessionId, modeId: 'plan' }, 5000), null);
        await new Promise((resolve) => setImmediate(resolve));
        const commands = notifications.find((item) => item.method === 'session/update' && item.params.update.sessionUpdate === 'available_commands_update');
        assert.deepEqual(commands.params.update.availableCommands.map((command) => command.name), ['sessions', 'compact']);
        assert.deepEqual(await peer.request('session/close', { sessionId: session.sessionId }, 5000), {});
    } catch (error) {
        error.message += '\n' + stderr;
        throw error;
    } finally {
        peer.close();
        lines.close();
    }
});
