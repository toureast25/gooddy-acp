const fs = require('fs');
const path = require('path');
const { providerEnv, readProviderEnv } = require('./config');
const { ensureModeTools } = require('./mode-tools');
const { ensurePrompts } = require('./prompts');
const { bundledNode, ensureRuntime, resolveNode, runtimeHint, systemNode } = require('./runtime');

function yamlQuote(value) {
    return JSON.stringify(String(value).replace(/\\/g, '/'));
}

// Environment keys of the drivers and frontends that were removed. setup drops
// them from an existing provider block instead of keeping them as custom ones.
const RETIRED_ENV = new Set([
    'GOODDY_BROWSER',
    'GOODDY_BROWSER_ID',
    'GOODDY_NODE',
    'GOODDY_OPENAI_HOST',
    'GOODDY_OPENAI_PORT',
    'GOODDY_OPENAI_MODEL',
    'GOODDY_OPENAI_CWD',
]);

function sectionBounds(lines, name) {
    const start = lines.findIndex((line) => new RegExp('^' + name + ':\\s*(?:#.*)?$').test(line));
    if (start < 0) return { start: -1, end: lines.length };
    let end = lines.length;
    for (let index = start + 1; index < lines.length; index++) {
        if (/^[A-Za-z_][A-Za-z0-9_-]*:\s*(?:#.*)?$/.test(lines[index])) {
            end = index;
            break;
        }
    }
    return { start, end };
}

function entryBounds(lines, start, end, name) {
    const namePattern = new RegExp('^\\s*-?\\s*name:\\s*["\']?' + name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '["\']?\\s*$');
    const entries = [];
    for (let index = start + 1; index < end; index++) {
        if (/^  - /.test(lines[index])) entries.push(index);
    }
    for (let position = 0; position < entries.length; position++) {
        const entryStart = entries[position];
        const entryEnd = entries[position + 1] ?? end;
        const block = lines.slice(entryStart, entryEnd);
        if (block.some((line) => namePattern.test(line))) return { start: entryStart, end: entryEnd };
    }
    return null;
}

function providerBlock(config, extraEnv = {}) {
    const values = providerEnv(config);
    const env = Object.entries(values)
        .map(([name, value]) => '        ' + name + ': ' + yamlQuote(value));
    // Keep hand-written variables that gooddy-acp does not know about. They
    // may be proxy settings or other values the user added in the UI.
    for (const name of Object.keys(extraEnv)) {
        // Keys of a driver that no longer exists would stay in the settings UI
        // looking meaningful, so setup drops them instead of preserving them.
        if (RETIRED_ENV.has(name)) continue;
        if (!Object.prototype.hasOwnProperty.call(values, name)) {
            env.push('        ' + name + ': ' + yamlQuote(extraEnv[name]));
        }
    }
    return [
        '  - name: gooddy',
        '    type: acp',
        '    acp:',
        // The bundled portable runtime is used by default, so a machine with
        // no Node.js installed can run the provider. A development checkout
        // without runtime/ falls back to the Node that runs setup.
        '      command: ' + yamlQuote(resolveNode()),
        '      args:',
        '        - ' + yamlQuote(path.join(__dirname, '..', 'bin', 'gooddy-acp.js')),
        '      env:',
        ...env,
        '      modes:',
        '        plan: plan',
        '        ask: ask',
        '      permissions: ask',
        '      process: shared',
        '      idle_timeout_ms: 0',
    ];
}

function addModel(lines) {
    const { start, end } = sectionBounds(lines, 'models');
    const entry = '  - model: gooddy/google-ai-mode';
    if (start < 0) {
        if (lines.length && lines[lines.length - 1] !== '') lines.push('');
        lines.push('models:', entry, '');
        return;
    }
    if (lines.slice(start + 1, end).some((line) => /^\s*-?\s*model:\s*["']?gooddy\/google-ai-mode["']?\s*$/.test(line))) return;
    let insert = end;
    while (insert > start + 1 && lines[insert - 1].trim() === '') insert--;
    lines.splice(insert, 0, entry);
}

function updateConfig(source, config) {
    const eol = source.includes('\r\n') ? '\r\n' : '\n';
    const lines = source.replace(/\r\n/g, '\n').split('\n');
    const { start, end } = sectionBounds(lines, 'providers');
    const existingEnv = readProviderEnv(source, 'gooddy');
    const block = providerBlock(config, existingEnv);
    if (start < 0) {
        if (lines.length && lines[lines.length - 1] !== '') lines.push('');
        lines.push('providers:', ...block, '');
    } else {
        const existing = entryBounds(lines, start, end, 'gooddy');
        if (existing) {
            let replaceEnd = existing.start;
            for (let index = existing.start; index < existing.end; index++) {
                if (lines[index].trim() && !lines[index].trimStart().startsWith('#')) replaceEnd = index + 1;
            }
            lines.splice(existing.start, replaceEnd - existing.start, ...block);
        } else {
            let insert = end;
            while (insert > start + 1 && lines[insert - 1].trim() === '') insert--;
            lines.splice(insert, 0, ...block);
        }
    }
    addModel(lines);
    return lines.join(eol);
}

function parseArgs(args) {
    const options = { dryRun: false, downloadRuntime: false };
    for (let index = 0; index < args.length; index++) {
        if (args[index] === '--dry-run') options.dryRun = true;
        else if (args[index] === '--download-runtime') options.downloadRuntime = true;
        else throw new Error('Unknown setup option: ' + args[index]);
    }
    return options;
}

// The settings UI reads Coddy's in-process config, not config.yaml. A running
// Coddy keeps the provider env it loaded at startup, so writing the file alone
// still shows only the old variables. Reloading through the config API keeps
// the whole list visible without a restart; when Coddy is not running, the
// next start reads the file and the caller is told to restart.
async function reloadLiveProviderEnv(config, desired, dependencies = {}) {
    const fetchImpl = dependencies.fetch || globalThis.fetch;
    const base = String(config.baseUrl || '').trim().replace(/\/+$/, '');
    if (!base || typeof fetchImpl !== 'function') return 'not available';
    const headers = { accept: 'application/json' };
    if (config.token) headers.authorization = 'Bearer ' + config.token;
    let response;
    try {
        response = await fetchImpl(base + '/coddy/config', { headers, signal: AbortSignal.timeout(3000) });
    } catch {
        return 'Coddy is not running; it will show them on the next start';
    }
    if (!response.ok) return 'config API returned HTTP ' + response.status;
    let document;
    try {
        document = await response.json();
    } catch {
        return 'config API returned invalid JSON';
    }
    const provider = (document.providers || []).find((item) => item.name === 'gooddy');
    if (!provider) return 'gooddy provider is not in the live config';
    provider.acp = provider.acp || {};
    const env = { ...(provider.acp.env || {}) };
    let changed = false;
    for (const [name, value] of Object.entries(desired)) {
        if (Object.prototype.hasOwnProperty.call(env, name) && String(env[name]) === String(value)) continue;
        env[name] = String(value);
        changed = true;
    }
    if (!changed) return 'already up to date';
    provider.acp.env = env;
    try {
        const put = await fetchImpl(base + '/coddy/config', {
            method: 'PUT',
            headers: { ...headers, 'content-type': 'application/json' },
            body: JSON.stringify(document),
            signal: AbortSignal.timeout(15000),
        });
        return put.ok ? 'reloaded in Coddy settings' : 'config API returned HTTP ' + put.status;
    } catch (error) {
        return 'reload failed: ' + error.message;
    }
}

async function setup(config, args) {
    const options = parseArgs(args);
    // The provider runs on the system Node that installed it. The portable
    // runtime is prepared only when that Node is too old, and downloaded only
    // when --download-runtime asked for it.
    if (!options.dryRun && !systemNode()) {
        await ensureRuntime({ allowDownload: options.downloadRuntime, log: (line) => console.log(line) });
    }
    const runtimeLine = () => {
        if (systemNode()) return 'Runtime: ' + process.execPath + ' (system Node ' + process.version + ')';
        const node = resolveNode();
        return 'Runtime: ' + node + (bundledNode() ? ' (portable)' : ' (' + runtimeHint() + ')');
    };
    let source = '';
    try {
        source = fs.readFileSync(config.configFile, 'utf8');
    } catch (error) {
        if (error.code !== 'ENOENT') throw error;
    }
    const updated = updateConfig(source || 'providers:\n\nmodels:\n', config);
    if (options.dryRun) {
        process.stdout.write(updated);
        return;
    }
    const createdModes = ensureModeTools(config.modesConfigPath);
    const createdPrompts = ensurePrompts(config.promptsConfigPath);
    if (updated === source) {
        const reload = await reloadLiveProviderEnv(config, providerEnv(config));
        console.log('gooddy provider is already configured in ' + config.configFile);
        console.log('Mode tools: ' + config.modesConfigPath + (createdModes ? ' (created)' : ''));
        console.log('Prompts: ' + config.promptsConfigPath + (createdPrompts ? ' (created)' : ''));
        console.log(runtimeLine());
        console.log('Environment variables: ' + reload);
        return;
    }
    fs.mkdirSync(path.dirname(config.configFile), { recursive: true });
    if (source) fs.writeFileSync(config.configFile + '.gooddy-acp.bak', source);
    const temporary = config.configFile + '.gooddy-acp.tmp';
    fs.writeFileSync(temporary, updated);
    fs.renameSync(temporary, config.configFile);
    const reload = await reloadLiveProviderEnv(config, providerEnv(config));
    console.log('Configured gooddy/google-ai-mode in ' + config.configFile);
    console.log('Mode tools: ' + config.modesConfigPath + (createdModes ? ' (created)' : ''));
    console.log('Prompts: ' + config.promptsConfigPath + (createdPrompts ? ' (created)' : ''));
    console.log(runtimeLine());
    console.log('Environment variables: ' + reload);
    console.log('Restart Coddy so it starts the gooddy provider. gooddy-acp drives Chrome over the DevTools port and needs no browser extension.');
    console.log('Keep the Coddy desktop window open. To share its Chrome profile with Google, start it as:');
    console.log('  coddy desktop --browser "' + path.join(__dirname, '..', 'bin', 'coddy-chrome-cdp.cmd') + '"');
    console.log('Without that flag gooddy-acp uses its own Chrome profile and never touches the Coddy window.');
}

async function doctor(config) {
    const browser = new (require('./cdp-browser').CdpBrowser)(config);
    try {
        const setup = await browser.setup();
        console.log('Driver: Chrome DevTools');
        console.log('Chrome: ' + (config.cdpUrl || 'http://127.0.0.1:' + config.cdpPort));
        console.log('Connected: ' + (setup?.connected || []).map((item) => item.name + ' (' + item.id + ')').join(', '));
        const browsers = await browser.list({ sessionId: 'doctor' });
        if (!browsers.length) {
            console.log('No browser is visible. Let gooddy-acp start Chrome with the DevTools port.');
            process.exitCode = 1;
            return;
        }
        for (const item of browsers) {
            console.log(item.name + ': ' + item.tabs.length + ' open tab(s)');
            for (const tab of item.tabs.slice(0, 10)) console.log('  [' + tab.id + '] ' + (tab.title || tab.url || 'about:blank'));
        }
    } finally {
        await browser.close?.();
    }
}

module.exports = { setup, doctor, updateConfig, reloadLiveProviderEnv };
