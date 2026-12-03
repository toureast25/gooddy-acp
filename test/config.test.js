const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { loadConfig } = require('../src/config');

test('loads Coddy connection settings without storing the token', () => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-config-'));
    fs.writeFileSync(path.join(home, 'config.yaml'), [
        'httpserver:',
        '  port: 14444',
        '  auth_token: "${TEST_CODDY_TOKEN}"',
        'browser:',
        '  port: 19999',
        '  auth_token: ignored-extension-key',
        '',
    ].join('\n'));
    const config = loadConfig({ CODDY_HOME: home, TEST_CODDY_TOKEN: 'secret-value' });
    assert.equal(config.baseUrl, 'http://127.0.0.1:14444');
    assert.equal(config.token, 'secret-value');
    assert.equal(config.maxToolRounds, 8);
    assert.equal(config.contextWindowTokens, 64000);
    assert.equal(config.compactThresholdPercent, 70);
    assert.equal(config.compactKeepRecentTurns, 2);
    assert.equal(config.compactEnabled, true);
    assert.equal(config.compactAuto, true);
});

test('CDP defaults keep the Google AI Mode settings', () => {
    const config = loadConfig({ CODDY_HOME: process.cwd() });
    assert.equal(config.chromeProfile, '');
    assert.equal(config.headless, true);
    assert.equal(config.blockMedia, true);
    assert.equal(config.keepCoddyForeground, true);
    assert.equal(config.googleUrl, 'https://www.google.com/aimode?udm=50&nfpr=1');
    assert.equal(config.googlePromptMaxChars, 8192);
    assert.equal(config.attachmentUpload, 'auto');
    assert.equal(config.historyMode, 'attach');
});

test('GOODDY_HEADLESS=false brings the browser window back', () => {
    assert.equal(loadConfig({ CODDY_HOME: process.cwd(), GOODDY_HEADLESS: 'false' }).headless, false);
    assert.equal(loadConfig({ CODDY_HOME: process.cwd(), GOODDY_HEADLESS: '1' }).headless, true);
});

test('GOODDY_HISTORY switches the compacted transcript between attachment and drop', () => {
    assert.equal(loadConfig({ CODDY_HOME: process.cwd(), GOODDY_HISTORY: '1' }).historyMode, 'attach');
    assert.equal(loadConfig({ CODDY_HOME: process.cwd(), GOODDY_HISTORY: '0' }).historyMode, 'drop');
    assert.equal(loadConfig({ CODDY_HOME: process.cwd(), GOODDY_HISTORY: '2' }).historyMode, 'drop');
    assert.equal(loadConfig({ CODDY_HOME: process.cwd(), GOODDY_HISTORY: 'off' }).historyMode, 'drop');
    assert.equal(loadConfig({ CODDY_HOME: process.cwd(), GOODDY_HISTORY: 'что-то' }).historyMode, 'attach');
});

test('compaction settings can be overridden and bounded', () => {
    const config = loadConfig({
        CODDY_HOME: process.cwd(),
        GOODDY_GOOGLE_PROMPT_MAX_CHARS: '4096',
        GOODDY_COMPACT_ENABLED: '0',
        GOODDY_COMPACT_AUTO: 'false',
        GOODDY_CONTEXT_WINDOW_TOKENS: '32000',
        GOODDY_COMPACT_THRESHOLD_PERCENT: '150',
        GOODDY_COMPACT_KEEP_RECENT_TURNS: '0',
    });
    assert.equal(config.googlePromptMaxChars, 4096);
    assert.equal(config.compactEnabled, false);
    assert.equal(config.compactAuto, false);
    assert.equal(config.contextWindowTokens, 32000);
    assert.equal(config.compactThresholdPercent, 100);
    assert.equal(config.compactKeepRecentTurns, 0);
});

test('a zero or empty GOODDY_CONTEXT_WINDOW_TOKENS disables automatic compaction', () => {
    assert.equal(loadConfig({ CODDY_HOME: process.cwd(), GOODDY_CONTEXT_WINDOW_TOKENS: '0' }).contextWindowTokens, 0);
    assert.equal(loadConfig({ CODDY_HOME: process.cwd(), GOODDY_CONTEXT_WINDOW_TOKENS: '' }).contextWindowTokens, 0);
    assert.equal(loadConfig({ CODDY_HOME: process.cwd() }).contextWindowTokens, 64000);
});

test('the basic toolset is the default and GOODDY_TOOLSET restores full discovery', () => {
    assert.equal(loadConfig({ CODDY_HOME: process.cwd() }).toolset, 'basic');
    assert.equal(loadConfig({ CODDY_HOME: process.cwd(), GOODDY_TOOLSET: 'basic' }).toolset, 'basic');
    assert.equal(loadConfig({ CODDY_HOME: process.cwd(), GOODDY_TOOLSET: 'full' }).toolset, 'full');
    assert.equal(loadConfig({ CODDY_HOME: process.cwd(), GOODDY_TOOLSET: 'FULL' }).toolset, 'full');
    assert.equal(loadConfig({ CODDY_HOME: process.cwd(), GOODDY_TOOLSET: 'nonsense' }).toolset, 'basic');
    assert.equal(loadConfig({ CODDY_HOME: process.cwd() }).coddyScheduler, false);
    assert.equal(loadConfig({ CODDY_HOME: process.cwd(), GOODDY_CODDY_SCHEDULER: '1' }).coddyScheduler, true);
    assert.equal(loadConfig({ CODDY_HOME: process.cwd() }).commandTimeoutMs, 120000);
});

test('reads settings-UI provider env from config.yaml with the process env winning', () => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-config-env-'));
    fs.writeFileSync(path.join(home, 'config.yaml'), [
        'providers:',
        '  - name: gooddy',
        '    type: acp',
        '    acp:',
        '      command: node',
        '      env:',
        '        CODDY_HOME: "' + home.replace(/\\/g, '/') + '"',
        '        GOODDY_CODDY_URL: "http://127.0.0.1:15000"',
        '        GOODDY_MAX_TOOL_ROUNDS: "3"',
        '        GOODDY_TOOLSET: "full"',
        '        GOODDY_CODDY_SCHEDULER: "true"',
        '      modes:',
        '        plan: plan',
        '  - name: other',
        '    type: acp',
        '',
    ].join('\n'));
    const config = loadConfig({ CODDY_HOME: home });
    assert.equal(config.baseUrl, 'http://127.0.0.1:15000');
    assert.equal(config.maxToolRounds, 3);
    assert.equal(config.toolset, 'full');
    assert.equal(config.coddyScheduler, true);
    const overridden = loadConfig({ CODDY_HOME: home, GOODDY_TOOLSET: 'basic' });
    assert.equal(overridden.toolset, 'basic');
});
