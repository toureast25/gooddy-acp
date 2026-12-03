const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { spawn } = require('child_process');
const readline = require('readline');
const { loadConfig, readProviderEnv } = require('../src/config');
const { setup } = require('../src/setup');
const { RpcPeer } = require('../src/rpc');

const ROOT = path.join(__dirname, '..');
const ENTRY = path.join(ROOT, 'bin', 'gooddy-acp.js');
const INSTALL_ENV = {
    GOODDY_CODDY_URL: 'http://127.0.0.1:16000',
    GOODDY_GOOGLE_URL: 'https://example.test/aimode',
    GOODDY_MAX_TOOL_ROUNDS: '3',
};

function freshHome() {
    return fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-clean-install-'));
}

function readInstalled(home) {
    return fs.readFileSync(path.join(home, 'config.yaml'), 'utf8');
}

// A machine that has never run gooddy-acp: the home exists, config.yaml does not.
async function install(home, mock, extraEnv = {}) {
    const config = loadConfig({ CODDY_HOME: home, ...INSTALL_ENV, ...extraEnv });
    mock?.method(console, 'log', () => {});
    await setup(config, []);
    return config;
}

function childEnv(home) {
    const env = { ...process.env, CODDY_HOME: home };
    // The installed config.yaml must be the only source of the provider
    // settings, so nothing GOODDY_* leaks in from the test process.
    for (const key of Object.keys(env)) {
        if (/^GOODDY_/.test(key)) delete env[key];
    }
    return env;
}

test('a clean install registers the provider once in a valid Coddy config', async (t) => {
    const home = freshHome();
    t.after(() => fs.rmSync(home, { recursive: true, force: true }));
    assert.equal(fs.existsSync(path.join(home, 'config.yaml')), false);

    await install(home, t.mock);
    const yaml = readInstalled(home);

    assert.equal((yaml.match(/^  - name: gooddy$/gm) || []).length, 1);
    assert.match(yaml, /^    type: acp$/m);
    assert.equal((yaml.match(/^  - model: gooddy\/google-ai-mode$/gm) || []).length, 1);

    const command = /^      command: "(.*)"$/m.exec(yaml)?.[1];
    assert.ok(command, 'the provider command is missing');
    assert.ok(fs.existsSync(command), 'the provider command must be an executable: ' + command);
    const args = /^      args:\n        - "(.*)"$/m.exec(yaml)?.[1];
    assert.ok(args, 'the provider args are missing');
    assert.equal(path.resolve(args), path.resolve(ENTRY));

    assert.match(yaml, /^      modes:\n        plan: plan\n        ask: ask$/m);
    assert.match(yaml, /^      permissions: ask$/m);
    assert.match(yaml, /^      process: shared$/m);
    assert.match(yaml, /^      idle_timeout_ms: 0$/m);
    assert.doesNotMatch(yaml, /GOODDY_BROWSER|GOODDY_NODE|GOODDY_OPENAI/);
});

test('a clean install writes the settings Coddy passes to the provider', async (t) => {
    const home = freshHome();
    t.after(() => fs.rmSync(home, { recursive: true, force: true }));

    await install(home, t.mock);
    const yaml = readInstalled(home);
    const env = readProviderEnv(yaml, 'gooddy');
    const posix = (value) => value.replace(/\\/g, '/');

    assert.equal(env.CODDY_HOME, posix(home));
    assert.equal(env.GOODDY_CODDY_URL, 'http://127.0.0.1:16000');
    assert.equal(env.GOODDY_GOOGLE_URL, 'https://example.test/aimode');
    assert.equal(env.GOODDY_MAX_TOOL_ROUNDS, '3');
    assert.equal(env.GOODDY_MODES_CONFIG, posix(path.join(home, 'gooddy', 'modes.json')));
    assert.equal(env.GOODDY_PROMPTS_CONFIG, posix(path.join(home, 'gooddy', 'prompts.json')));
    assert.equal(env.GOODDY_TOOLSET, 'basic');
    assert.equal(env.GOODDY_HISTORY, 'attach');

    // The files those two settings point at are created by the install.
    assert.ok(fs.existsSync(path.join(home, 'gooddy', 'modes.json')));
    assert.ok(fs.existsSync(path.join(home, 'gooddy', 'prompts.json')));
});

test('the provider reads the installed config without any GOODDY_ environment', async (t) => {
    const home = freshHome();
    t.after(() => fs.rmSync(home, { recursive: true, force: true }));
    await install(home, t.mock);

    // Same lookup the provider does at startup, in its own process and with a
    // stripped environment: everything must come from config.yaml.
    const script = 'const {loadConfig}=require(' + JSON.stringify(path.join(ROOT, 'src', 'config.js')) + ');'
        + 'const c=loadConfig();'
        + 'console.log(JSON.stringify({googleUrl:c.googleUrl,maxToolRounds:c.maxToolRounds,baseUrl:c.baseUrl,'
        + 'toolset:c.toolset,history:c.historyMode,modes:c.modesConfigPath}));';
    const child = spawn(process.execPath, ['-e', script], { env: childEnv(home), windowsHide: true });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (chunk) => { stdout += chunk; });
    child.stderr.on('data', (chunk) => { stderr += chunk; });
    const code = await new Promise((resolve) => child.once('exit', resolve));
    assert.equal(code, 0, stderr);

    const seen = JSON.parse(stdout.trim());
    assert.equal(seen.googleUrl, 'https://example.test/aimode');
    assert.equal(seen.maxToolRounds, 3);
    assert.equal(seen.baseUrl, 'http://127.0.0.1:16000');
    assert.equal(seen.toolset, 'basic');
    assert.equal(seen.history, 'attach');
    assert.equal(path.resolve(seen.modes), path.resolve(path.join(home, 'gooddy', 'modes.json')));
});

test('a second install changes nothing and keeps other Coddy providers', async (t) => {
    const home = freshHome();
    t.after(() => fs.rmSync(home, { recursive: true, force: true }));
    fs.writeFileSync(path.join(home, 'config.yaml'), [
        'providers:',
        '  - name: qoder',
        '    type: acp',
        '    acp:',
        '      command: qoder',
        '',
        'agent:',
        '  model: qoder/auto',
        '',
        'models:',
        '  - model: qoder/auto',
        '',
    ].join('\n'));

    await install(home, t.mock);
    const first = readInstalled(home);
    assert.match(first, /  - name: qoder\n    type: acp/);
    assert.equal((first.match(/^  - name: gooddy$/gm) || []).length, 1);
    assert.equal((first.match(/^  - model: gooddy\/google-ai-mode$/gm) || []).length, 1);
    assert.match(first, /^  - model: qoder\/auto$/m);

    await install(home, t.mock);
    assert.equal(readInstalled(home), first);
    assert.equal((readInstalled(home).match(/^  - name: gooddy$/gm) || []).length, 1);
});

test('a freshly installed provider answers the ACP handshake', async (t) => {
    const home = freshHome();
    t.after(() => fs.rmSync(home, { recursive: true, force: true }));
    await install(home, t.mock);

    const child = spawn(process.execPath, [ENTRY, 'acp'], {
        env: childEnv(home),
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
        const initialized = await peer.request('initialize', { protocolVersion: 1, clientCapabilities: {} }, 10000);
        assert.equal(initialized.agentInfo.name, 'gooddy-acp');
        assert.match(initialized.agentInfo.title, /Chrome DevTools/);

        const session = await peer.request('session/new', { cwd: home, mcpServers: [] }, 10000);
        assert.match(session.sessionId, /^gooddy_/);
        assert.deepEqual(session.modes.availableModes.map((mode) => mode.id), ['agent', 'plan', 'ask']);
        assert.ok(session.configOptions.some((option) => option.id === 'mode'));

        assert.deepEqual(await peer.request('session/set_mode', { sessionId: session.sessionId, modeId: 'plan' }, 10000), null);
        await new Promise((resolve) => setImmediate(resolve));
        assert.ok(
            notifications.some((item) => item.method === 'session/update'
                && item.params.update.sessionUpdate === 'available_commands_update'),
            'the installed provider must advertise its slash commands',
        );
        assert.deepEqual(await peer.request('session/close', { sessionId: session.sessionId }, 10000), {});
    } catch (error) {
        error.message += '\n' + stderr;
        throw error;
    } finally {
        peer.close();
        lines.close();
    }
});
