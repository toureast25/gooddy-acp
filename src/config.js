const fs = require('fs');
const os = require('os');
const path = require('path');

function readJson(file) {
    try {
        return JSON.parse(fs.readFileSync(file, 'utf8'));
    } catch {
        return null;
    }
}

function yamlScalar(source, key, section = '') {
    const escaped = key.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    let scope = source;
    if (section) {
        const sectionName = section.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
        const header = new RegExp('^' + sectionName + ':\\s*(?:#.*)?$', 'm').exec(source);
        if (!header) return '';
        const rest = source.slice(header.index + header[0].length);
        const next = /^[A-Za-z_][A-Za-z0-9_-]*:\s*(?:#.*)?$/m.exec(rest);
        scope = next ? rest.slice(0, next.index) : rest;
    }
    const match = scope.match(new RegExp('^\\s*' + escaped + ':\\s*(.*?)\\s*(?:#.*)?$', 'm'));
    if (!match) return '';
    return match[1].replace(/^(['"])(.*)\1$/, '$2').trim();
}

function booleanValue(value, fallback) {
    if (value === undefined || value === null || value === '') return fallback;
    return /^(1|true|yes|on)$/i.test(String(value));
}

function expandEnv(value, env) {
    return String(value || '').replace(/\$\{([A-Za-z_][A-Za-z0-9_]*)\}/g, (_, name) => env[name] || '');
}

function yamlValue(text) {
    const raw = String(text == null ? '' : text).trim();
    if (raw.startsWith('"')) {
        const match = /^("(?:\\.|[^"\\])*")/.exec(raw);
        if (match) {
            try {
                return JSON.parse(match[1]);
            } catch {}
        }
    }
    if (raw.startsWith("'")) {
        const end = raw.indexOf("'", 1);
        if (end > 0) return raw.slice(1, end).replace(/''/g, "'");
    }
    return raw.replace(/\s+#.*$/, '').trim();
}

// Reads the `acp.env` map of a provider from config.yaml. Coddy passes that
// map to the provider process, so the running agent already sees it; this
// fallback lets `setup`, `doctor` and standalone runs read the same values
// directly from the file, and lets setup keep what the settings UI wrote.
function readProviderEnv(source, name = 'gooddy') {
    const lines = String(source || '').replace(/\r\n/g, '\n').split('\n');
    const sectionStart = lines.findIndex((line) => /^providers:\s*(?:#.*)?$/.test(line));
    if (sectionStart < 0) return {};
    let sectionEnd = lines.length;
    for (let index = sectionStart + 1; index < lines.length; index++) {
        if (/^[A-Za-z_][A-Za-z0-9_-]*:\s*(?:#.*)?$/.test(lines[index])) {
            sectionEnd = index;
            break;
        }
    }
    const entries = [];
    for (let index = sectionStart + 1; index < sectionEnd; index++) {
        const item = /^(\s*)-\s+name:\s*['"]?([^'"\s#]+)['"]?\s*(?:#.*)?$/.exec(lines[index]);
        if (item) entries.push({ name: item[2], start: index });
    }
    const entry = entries.find((item) => item.name === name);
    if (!entry) return {};
    let entryEnd = sectionEnd;
    for (const item of entries) {
        if (item.start > entry.start) {
            entryEnd = item.start;
            break;
        }
    }
    let envLine = -1;
    for (let index = entry.start + 1; index < entryEnd; index++) {
        if (/^\s*env:\s*(?:#.*)?$/.test(lines[index])) {
            envLine = index;
            break;
        }
    }
    if (envLine < 0) return {};
    const envIndent = lines[envLine].match(/^\s*/)[0].length;
    const values = {};
    for (let index = envLine + 1; index < entryEnd; index++) {
        const line = lines[index];
        if (!line.trim() || /^\s*#/.test(line)) continue;
        if (line.match(/^\s*/)[0].length <= envIndent) break;
        const match = /^\s*([A-Za-z_][A-Za-z0-9_]*):\s*(.*)$/.exec(line);
        if (match) values[match[1]] = yamlValue(match[2]);
    }
    return values;
}

// Every knob gooddy-acp reads from the provider environment. setup writes
// this list into `acp.env` so Coddy's Settings -> Environment shows all of
// them, and the settings UI becomes the single place to tune the provider.
const ENV_FIELDS = [
    ['CODDY_HOME', (config) => config.home],
    ['GOODDY_CODDY_URL', (config) => config.baseUrl],
    ['GOODDY_CDP_PORT', (config) => config.cdpPort],
    ['GOODDY_CDP_URL', (config) => config.cdpUrl],
    ['GOODDY_CHROME_PATH', (config) => config.chromePath],
    ['GOODDY_CHROME_PROFILE', (config) => config.chromeProfile],
    ['GOODDY_CHROME_TAKEOVER', (config) => config.chromeTakeover],
    ['GOODDY_HEADLESS', (config) => config.headless],
    ['GOODDY_BLOCK_MEDIA', (config) => config.blockMedia],
    ['GOODDY_KEEP_CODDY_FOREGROUND', (config) => config.keepCoddyForeground],
    ['GOODDY_GOOGLE_URL', (config) => config.googleUrl],
    ['GOODDY_GOOGLE_PROMPT_MAX_CHARS', (config) => config.googlePromptMaxChars],
    ['GOODDY_TIMEOUT_MS', (config) => config.timeoutMs],
    ['GOODDY_POLL_INTERVAL_MS', (config) => config.pollIntervalMs],
    ['GOODDY_IDLE_CLOSE_MS', (config) => config.idleCloseMs],
    ['GOODDY_ATTACHMENT_UPLOAD', (config) => config.attachmentUpload],
    ['GOODDY_NATIVE_FILE_DIALOG_TIMEOUT_MS', (config) => config.nativeDialogTimeoutMs],
    ['GOODDY_SIGN_IN_TIMEOUT_MS', (config) => config.signInTimeoutMs],
    ['GOODDY_TAB_LOAD_TIMEOUT_MS', (config) => config.tabLoadTimeoutMs],
    ['GOODDY_MCP_CONFIG', (config) => config.mcpConfigPath],
    ['GOODDY_ALLOW_PROJECT_MCP', (config) => config.allowProject],
    ['GOODDY_MCP_TIMEOUT_MS', (config) => config.mcpTimeoutMs],
    ['GOODDY_MAX_TOOLS', (config) => config.maxTools],
    ['GOODDY_TOOLSET', (config) => config.toolset],
    ['GOODDY_MODES_CONFIG', (config) => config.modesConfigPath],
    ['GOODDY_PROMPTS_CONFIG', (config) => config.promptsConfigPath],
    ['GOODDY_CODDY_SCHEDULER', (config) => config.coddyScheduler],
    ['GOODDY_COMMAND_TIMEOUT_MS', (config) => config.commandTimeoutMs],
    ['GOODDY_MAX_TOOL_ROUNDS', (config) => config.maxToolRounds],
    ['GOODDY_NATIVE_TASK_TIMEOUT_MS', (config) => config.nativeTaskTimeoutMs],
    ['GOODDY_QUESTION_TIMEOUT_MS', (config) => config.questionTimeoutMs],
    ['GOODDY_COMPACT_ENABLED', (config) => config.compactEnabled],
    ['GOODDY_COMPACT_AUTO', (config) => config.compactAuto],
    ['GOODDY_CONTEXT_WINDOW_TOKENS', (config) => config.contextWindowTokens],
    ['GOODDY_COMPACT_THRESHOLD_PERCENT', (config) => config.compactThresholdPercent],
    ['GOODDY_COMPACT_KEEP_RECENT_TURNS', (config) => config.compactKeepRecentTurns],
    ['GOODDY_RESPONSE_HEADING', (config) => config.responseHeading],
    ['GOODDY_FORMAT', (config) => config.format],
    ['GOODDY_HISTORY', (config) => config.historyMode],
    ['GOODDY_DEBUG', (config) => config.debug],
];

function providerEnv(config) {
    const values = {};
    for (const [name, read] of ENV_FIELDS) values[name] = String(read(config) ?? '');
    return values;
}

function loadConfig(environment = process.env) {
    const home = path.resolve(environment.CODDY_HOME || path.join(os.homedir(), '.coddy'));
    const configFile = environment.GOODDY_CONFIG || path.join(home, 'config.yaml');
    const fileConfig = readJson(environment.GOODDY_CONFIG) || {};
    let yaml = '';
    try {
        yaml = fs.readFileSync(configFile, 'utf8');
    } catch {}

    // The provider environment from Coddy's settings is a fallback for the
    // real process environment, which stays authoritative because Coddy
    // injects it when it starts the agent.
    const env = { ...environment };
    for (const [name, value] of Object.entries(readProviderEnv(yaml, 'gooddy'))) {
        if (env[name] === undefined || env[name] === '') env[name] = expandEnv(value, environment);
    }

    const port = expandEnv(yamlScalar(yaml, 'port', 'httpserver'), env) || env.CODDY_HTTP_PORT || '12345';
    const token = env.GOODDY_CODDY_TOKEN
        || env.CODDY_HTTP_TOKEN
        || expandEnv(yamlScalar(yaml, 'auth_token', 'httpserver'), env);
    const baseUrl = String(env.GOODDY_CODDY_URL || fileConfig.coddy?.baseUrl || 'http://127.0.0.1:' + port)
        .trim().replace(/\/+$/, '');

    return {
        home,
        configFile,
        baseUrl,
        token,
        cdpPort: positive(env.GOODDY_CDP_PORT, fileConfig.browser?.cdpPort, 9222),
        cdpUrl: String(env.GOODDY_CDP_URL || fileConfig.browser?.cdpUrl || '').trim(),
        chromePath: String(env.GOODDY_CHROME_PATH || fileConfig.browser?.chromePath || '').trim(),
        chromeProfile: String(env.GOODDY_CHROME_PROFILE || fileConfig.browser?.chromeProfile || '').trim(),
        chromeTakeover: booleanValue(env.GOODDY_CHROME_TAKEOVER, fileConfig.browser?.takeoverDesktop ?? false),
        // Headless is the default: the page runs over DevTools without a
        // visible window or tab, like an API. Set GOODDY_HEADLESS=false to
        // watch the browser or to sign in to Google for the first time.
        headless: booleanValue(env.GOODDY_HEADLESS, fileConfig.browser?.headless ?? true),
        blockMedia: booleanValue(env.GOODDY_BLOCK_MEDIA, fileConfig.browser?.blockMedia ?? true),
        keepCoddyForeground: booleanValue(env.GOODDY_KEEP_CODDY_FOREGROUND, fileConfig.browser?.keepCoddyForeground ?? true),
        googleUrl: String(env.GOODDY_GOOGLE_URL || fileConfig.google?.url || 'https://www.google.com/aimode?udm=50&nfpr=1').trim(),
        googlePromptMaxChars: positive(env.GOODDY_GOOGLE_PROMPT_MAX_CHARS, fileConfig.google?.promptMaxChars, 8192),
        timeoutMs: positive(env.GOODDY_TIMEOUT_MS, fileConfig.google?.timeoutMs, 240000),
        pollIntervalMs: positive(env.GOODDY_POLL_INTERVAL_MS, fileConfig.google?.pollIntervalMs, 500),
        idleCloseMs: positive(env.GOODDY_IDLE_CLOSE_MS, fileConfig.browser?.idleCloseMs, 300000),
        attachmentUpload: String(env.GOODDY_ATTACHMENT_UPLOAD || fileConfig.google?.attachmentUpload || 'auto').trim().toLowerCase(),
        nativeDialogTimeoutMs: positive(env.GOODDY_NATIVE_FILE_DIALOG_TIMEOUT_MS, fileConfig.google?.nativeDialogTimeoutMs, 40000),
        signInTimeoutMs: positive(env.GOODDY_SIGN_IN_TIMEOUT_MS, fileConfig.google?.signInTimeoutMs, 300000),
        tabLoadTimeoutMs: positive(env.GOODDY_TAB_LOAD_TIMEOUT_MS, fileConfig.google?.tabLoadTimeoutMs, 20000),
        mcpConfigPath: String(env.GOODDY_MCP_CONFIG || fileConfig.mcp?.configPath || path.join(home, 'mcp.json')).trim(),
        allowProject: booleanValue(env.GOODDY_ALLOW_PROJECT_MCP, fileConfig.mcp?.allowProject ?? false),
        mcpTimeoutMs: positive(env.GOODDY_MCP_TIMEOUT_MS, fileConfig.mcp?.timeoutMs, 60000),
        maxTools: positive(env.GOODDY_MAX_TOOLS, fileConfig.mcp?.maxTools, 80),
        toolset: toolsetValue(env.GOODDY_TOOLSET, fileConfig.agent?.toolset),
        modesConfigPath: String(env.GOODDY_MODES_CONFIG || fileConfig.agent?.modesConfig || path.join(home, 'gooddy', 'modes.json')).trim(),
        promptsConfigPath: String(env.GOODDY_PROMPTS_CONFIG || fileConfig.agent?.promptsConfig || path.join(home, 'gooddy', 'prompts.json')).trim(),
        // The raw Coddy scheduler stays hidden by default. Even in the full
        // toolset the model gets immediate tools and coddy_agent delegation,
        // but cannot create or run scheduled jobs on its own.
        coddyScheduler: booleanValue(env.GOODDY_CODDY_SCHEDULER, fileConfig.agent?.coddyScheduler ?? false),
        commandTimeoutMs: positive(env.GOODDY_COMMAND_TIMEOUT_MS, fileConfig.agent?.commandTimeoutMs, 120000),
        maxToolRounds: positive(env.GOODDY_MAX_TOOL_ROUNDS, fileConfig.agent?.maxToolRounds, 8),
        nativeTaskTimeoutMs: positive(env.GOODDY_NATIVE_TASK_TIMEOUT_MS, fileConfig.agent?.nativeTaskTimeoutMs, 600000),
        questionTimeoutMs: positive(env.GOODDY_QUESTION_TIMEOUT_MS, fileConfig.agent?.questionTimeoutMs, 300000),
        compactEnabled: booleanValue(env.GOODDY_COMPACT_ENABLED, fileConfig.compaction?.enable ?? true),
        compactAuto: booleanValue(env.GOODDY_COMPACT_AUTO, fileConfig.compaction?.autoEnable ?? true),
        contextWindowTokens: nonNegative(env.GOODDY_CONTEXT_WINDOW_TOKENS, fileConfig.compaction?.contextWindowTokens, 64000),
        compactThresholdPercent: percent(env.GOODDY_COMPACT_THRESHOLD_PERCENT, fileConfig.compaction?.thresholdPercent, 70),
        compactKeepRecentTurns: nonNegative(env.GOODDY_COMPACT_KEEP_RECENT_TURNS, fileConfig.compaction?.keepRecentTurns, 2),
        responseHeading: env.GOODDY_RESPONSE_HEADING || '',
        format: String(env.GOODDY_FORMAT || fileConfig.google?.format || 'markdown').trim().toLowerCase(),
        historyMode: historyMode(env.GOODDY_HISTORY, fileConfig.history?.mode),
        debug: /^(1|true|yes|on)$/i.test(env.GOODDY_DEBUG || ''),
    };
}

// GOODDY_TOOLSET: basic (default) offers only read, grep, write, run_command
// and memory. full restores MCP tools, Coddy session tools and immediate
// coddy_agent subagents; the raw scheduler still needs GOODDY_CODDY_SCHEDULER=1.
function toolsetValue(envValue, fileValue) {
    const raw = String(envValue ?? fileValue ?? '').trim().toLowerCase();
    return raw === 'full' ? 'full' : 'basic';
}

// GOODDY_HISTORY: 1 (default) forwards Coddy's compacted transcript as an
// attachment file; 0 or 2 drops it and sends only the real user message.
function historyMode(envValue, fileValue) {
    const raw = String(envValue ?? fileValue ?? '').trim().toLowerCase();
    if (!raw) return 'attach';
    return /^(0|2|off|drop|none|no|false)$/.test(raw) ? 'drop' : 'attach';
}

function positive(value, fallback, defaultValue) {
    const raw = value ?? fallback;
    const number = Number(raw);
    return Number.isFinite(number) && number > 0 ? number : defaultValue;
}

function nonNegative(value, fallback, defaultValue) {
    const raw = value ?? fallback;
    const number = Number(raw);
    return Number.isInteger(number) && number >= 0 ? number : defaultValue;
}

function percent(value, fallback, defaultValue) {
    const number = nonNegative(value, fallback, defaultValue);
    return number > 100 ? 100 : number;
}

module.exports = { loadConfig, readJson, yamlScalar, expandEnv, readProviderEnv, providerEnv };
