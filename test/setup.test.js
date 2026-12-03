const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { loadConfig } = require('../src/config');
const { updateConfig, reloadLiveProviderEnv } = require('../src/setup');

function tempHome() {
    return fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-setup-'));
}

test('lists every supported environment variable in the provider block', () => {
    const home = tempHome();
    const config = loadConfig({ CODDY_HOME: home });
    const updated = updateConfig('providers:\n\nmodels:\n', config, '');
    for (const name of [
        'CODDY_HOME',
        'GOODDY_CODDY_URL',
        'GOODDY_TOOLSET',
        'GOODDY_MODES_CONFIG',
        'GOODDY_GOOGLE_URL',
        'GOODDY_MAX_TOOL_ROUNDS',
        'GOODDY_CODDY_SCHEDULER',
        'GOODDY_COMMAND_TIMEOUT_MS',
        'GOODDY_QUESTION_TIMEOUT_MS',
        'GOODDY_CONTEXT_WINDOW_TOKENS',
        'GOODDY_HISTORY',
        'GOODDY_DEBUG',
    ]) {
        assert.match(updated, new RegExp('^\\s+' + name + ': ', 'm'), name + ' is missing');
    }
});

test('setup keeps values and extra variables written by the settings UI', () => {
    const home = tempHome();
    const source = [
        'providers:',
        '  - name: gooddy',
        '    type: acp',
        '    acp:',
        '      command: node',
        '      env:',
        '        CODDY_HOME: "' + home.replace(/\\/g, '/') + '"',
        '        GOODDY_CODDY_URL: "http://127.0.0.1:16000"',
        '        GOODDY_GOOGLE_URL: "https://example.test/aimode"',
        '        GOODDY_MAX_TOOL_ROUNDS: "3"',
        '        HTTPS_PROXY: "http://proxy.test:8080"',
        '      modes:',
        '        plan: plan',
        '',
        'models:',
        '',
    ].join('\n');
    fs.writeFileSync(path.join(home, 'config.yaml'), source);
    const fromFile = loadConfig({ CODDY_HOME: home });
    assert.equal(fromFile.googleUrl, 'https://example.test/aimode');
    assert.equal(fromFile.maxToolRounds, 3);

    const updated = updateConfig(source, fromFile, '');
    assert.match(updated, /GOODDY_GOOGLE_URL: "https:\/\/example\.test\/aimode"/);
    assert.match(updated, /GOODDY_MAX_TOOL_ROUNDS: "3"/);
    assert.match(updated, /HTTPS_PROXY: "http:\/\/proxy\.test:8080"/);
    assert.match(updated, /GOODDY_TOOLSET: "basic"/);
    assert.doesNotMatch(updated, /GOODDY_CODDY_TOKEN|CODDY_HTTP_TOKEN/);

    const again = updateConfig(updated, fromFile, '');
    assert.equal((again.match(/name: gooddy/g) || []).length, 1);
    assert.equal((again.match(/GOODDY_GOOGLE_URL/g) || []).length, 1);
    assert.equal((again.match(/HTTPS_PROXY/g) || []).length, 1);
    fs.writeFileSync(path.join(home, 'config.yaml'), updated);
    assert.equal(loadConfig({ CODDY_HOME: home }).maxToolRounds, 3);
    assert.equal(loadConfig({ CODDY_HOME: home }).googleUrl, 'https://example.test/aimode');
});

test('setup drops environment keys of removed drivers and frontends', () => {
    const home = tempHome();
    const source = [
        'providers:',
        '  - name: gooddy',
        '    type: acp',
        '    acp:',
        '      command: node',
        '      env:',
        '        CODDY_HOME: "' + home.replace(/\\/g, '/') + '"',
        '        GOODDY_BROWSER: "coddy"',
        '        GOODDY_BROWSER_ID: "chrome-home"',
        '        GOODDY_NODE: "gooddy-acp"',
        '        GOODDY_OPENAI_PORT: "4319"',
        '        HTTPS_PROXY: "http://proxy.test:8080"',
        '',
        'models:',
        '',
    ].join('\n');
    const updated = updateConfig(source, loadConfig({ CODDY_HOME: home }));
    assert.doesNotMatch(updated, /GOODDY_BROWSER|GOODDY_NODE|GOODDY_OPENAI_PORT/);
    assert.match(updated, /HTTPS_PROXY: "http:\/\/proxy\.test:8080"/);
});

test('preserves provider template comments after an incomplete gooddy entry', () => {
    const source = [
        'providers:',
        '  - name: gooddy',
        '    # - name: local',
        '    #   type: openai',
        '',
        '  - name: other',
        '    type: acp',
        '',
    ].join('\n');
    const updated = updateConfig(source, { home: 'C:/Users/test/.coddy', baseUrl: 'http://127.0.0.1:12345' }, '');
    assert.match(updated, /# - name: local/);
    assert.match(updated, /#   type: openai/);
    assert.match(updated, /  - name: other\n    type: acp/);
});

test('reloads a running Coddy so every provider env variable reaches the settings UI', async () => {
    const calls = [];
    const fetch = async (url, options = {}) => {
        calls.push({ url, options });
        if (!options.method) {
            return {
                ok: true,
                async json() {
                    return {
                        revision: 'rev-1',
                        providers: [{ name: 'gooddy', type: 'acp', acp: { env: { CODDY_HOME: 'C:/Users/test/.coddy' } } }],
                        models: [],
                    };
                },
            };
        }
        return { ok: true, async json() { return { ok: true }; } };
    };
    const result = await reloadLiveProviderEnv(
        { baseUrl: 'http://127.0.0.1:12345', token: 'tok' },
        { CODDY_HOME: 'C:/Users/test/.coddy', GOODDY_TOOLSET: 'basic' },
        { fetch },
    );
    assert.equal(result, 'reloaded in Coddy settings');
    assert.equal(calls.length, 2);
    assert.equal(calls[1].options.method, 'PUT');
    const sent = JSON.parse(calls[1].options.body);
    assert.equal(sent.providers[0].acp.env.GOODDY_TOOLSET, 'basic');
    assert.equal(sent.providers[0].acp.env.CODDY_HOME, 'C:/Users/test/.coddy');
    assert.equal(calls[0].options.headers.authorization, 'Bearer tok');
});

test('leaves the config untouched when the live environment is already complete', async () => {
    let puts = 0;
    const result = await reloadLiveProviderEnv(
        { baseUrl: 'http://127.0.0.1:12345' },
        { GOODDY_TOOLSET: 'basic' },
        {
            fetch: async (url, options = {}) => {
                if (options.method) puts++;
                return {
                    ok: true,
                    async json() {
                        return { providers: [{ name: 'gooddy', acp: { env: { GOODDY_TOOLSET: 'basic' } } }] };
                    },
                };
            },
        },
    );
    assert.equal(result, 'already up to date');
    assert.equal(puts, 0);
});

test('reports an offline Coddy instead of failing setup', async () => {
    const result = await reloadLiveProviderEnv(
        { baseUrl: 'http://127.0.0.1:1' },
        { GOODDY_TOOLSET: 'basic' },
        { fetch: async () => { throw new Error('offline'); } },
    );
    assert.match(result, /not running/);
});

test('registers one provider and model without touching other providers', () => {
    const source = [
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
    ].join('\n');
    const config = { home: 'C:/Users/test/.coddy', baseUrl: 'http://127.0.0.1:12345' };
    const updated = updateConfig(source, config);
    assert.match(updated, /name: gooddy/);
    assert.match(updated, /model: gooddy\/google-ai-mode/);
    assert.match(updated, /name: qoder/);
    assert.equal((updated.match(/name: gooddy/g) || []).length, 1);
    const again = updateConfig(updated, config);
    assert.equal((again.match(/name: gooddy/g) || []).length, 1);
    assert.equal((again.match(/model: gooddy\/google-ai-mode/g) || []).length, 1);
});
