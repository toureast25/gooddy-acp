// Per-mode tool availability for gooddy-acp. The file is plain JSON so it can
// be edited by hand or from the Coddy settings UI, and it is re-read on every
// turn: a change applies to the next prompt without restarting the provider.
//
// Each mode has two independent allowlists:
//
//   tools  native and Coddy tools (read, grep, coddy_agent:*, ...). Exact ids,
//          prefixes ending with '*' and '*' for every such tool.
//   mcp    MCP tools. true or '*' means every MCP tool, false or [] means none,
//          a list keeps only the named ones. Names may be written with the
//          transport prefix (mcp__server__tool) or as Coddy shows them
//          (server__tool); both match.
//
// The file is re-read on every turn. A mode written as a plain array is still
// accepted: it becomes `tools`, and MCP is inferred from the names in it ('*'
// or an MCP-looking name enables it, everything else leaves MCP off).

const fs = require('fs');
const path = require('path');

const DEFAULT_MODE_TOOLS = Object.freeze({
    agent: Object.freeze(['*']),
    plan: Object.freeze(['read', 'glob', 'grep', 'print_tree', 'plan', 'question']),
    ask: Object.freeze(['read', 'glob', 'grep', 'print_tree', 'question']),
});

const DEFAULT_MODE_MCP = Object.freeze({
    agent: Object.freeze({ allowed: true, patterns: Object.freeze(['*']) }),
    plan: Object.freeze({ allowed: false, patterns: Object.freeze([]) }),
    ask: Object.freeze({ allowed: false, patterns: Object.freeze([]) }),
});

const MODE_NAMES = Object.keys(DEFAULT_MODE_TOOLS);

function copyMcp(value) {
    return { allowed: Boolean(value.allowed), patterns: [...value.patterns] };
}

function copyDefaults() {
    return Object.fromEntries(MODE_NAMES.map((mode) => [mode, {
        tools: [...DEFAULT_MODE_TOOLS[mode]],
        mcp: copyMcp(DEFAULT_MODE_MCP[mode]),
    }]));
}

function normalizePatterns(value) {
    if (!Array.isArray(value)) return null;
    const patterns = [];
    for (const item of value) {
        if (typeof item !== 'string') continue;
        const pattern = item.trim();
        if (pattern) patterns.push(pattern);
    }
    return patterns;
}

// MCP ids look like `mcp__server__tool`, while Coddy shows the same tool as
// `server__tool`. A name with a double underscore is therefore an MCP tool.
function isMcpPattern(pattern) {
    const name = String(pattern || '');
    return name.startsWith('mcp__') || name.includes('__');
}

function inferMcp(patterns) {
    const mcpPatterns = patterns.filter(isMcpPattern);
    if (patterns.includes('*')) return { allowed: true, patterns: ['*'] };
    if (!mcpPatterns.length) return { allowed: false, patterns: [] };
    return { allowed: true, patterns: mcpPatterns };
}

function normalizeMcp(value, tools) {
    if (value === true || value === '*') return { allowed: true, patterns: ['*'] };
    if (value === false) return { allowed: false, patterns: [] };
    const patterns = normalizePatterns(value);
    if (patterns) return { allowed: patterns.length > 0, patterns };
    return inferMcp(tools);
}

function normalizeMode(value, fallbackTools) {
    if (Array.isArray(value)) {
        const tools = normalizePatterns(value) || [...fallbackTools];
        return { tools, mcp: inferMcp(tools) };
    }
    if (value && typeof value === 'object' && !Array.isArray(value)) {
        const tools = normalizePatterns(value.tools) || [...fallbackTools];
        return { tools, mcp: normalizeMcp(value.mcp, tools) };
    }
    return { tools: [...fallbackTools], mcp: { allowed: false, patterns: [] } };
}

function readModeConfig(file) {
    const result = copyDefaults();
    if (!file) return result;
    let parsed;
    try {
        parsed = JSON.parse(fs.readFileSync(file, 'utf8'));
    } catch {
        return result;
    }
    const source = parsed?.modes && typeof parsed.modes === 'object' ? parsed.modes : parsed;
    if (!source || typeof source !== 'object' || Array.isArray(source)) return result;
    for (const mode of MODE_NAMES) {
        if (!Object.prototype.hasOwnProperty.call(source, mode)) continue;
        result[mode] = normalizeMode(source[mode], DEFAULT_MODE_TOOLS[mode]);
    }
    return result;
}

function readModeTools(file) {
    const config = readModeConfig(file);
    return Object.fromEntries(MODE_NAMES.map((mode) => [mode, config[mode].tools]));
}

function readModeMcp(file) {
    const config = readModeConfig(file);
    return Object.fromEntries(MODE_NAMES.map((mode) => [mode, config[mode].mcp]));
}

function ensureModeTools(file) {
    if (!file) return false;
    if (fs.existsSync(file)) return false;
    const payload = {
        modes: {
            agent: { tools: ['*'], mcp: true },
            plan: { tools: ['read', 'glob', 'grep', 'print_tree', 'plan', 'question'], mcp: false },
            ask: { tools: ['read', 'glob', 'grep', 'print_tree', 'question'], mcp: false },
        },
    };
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, JSON.stringify(payload, null, 2) + '\n', 'utf8');
    return true;
}

function matchesTool(id, patterns) {
    const name = String(id || '');
    for (const pattern of patterns || []) {
        if (pattern === '*') return true;
        if (pattern.endsWith('*')) {
            if (name.startsWith(pattern.slice(0, -1))) return true;
        } else if (name === pattern) {
            return true;
        }
    }
    return false;
}

// MCP ids carry the mcp__ prefix, but users and Coddy itself write the shorter
// server__tool form. Accept both, so one config entry matches either spelling.
function matchesMcpTool(id, patterns) {
    const name = String(id || '');
    for (const pattern of patterns || []) {
        if (pattern === '*') return true;
        if (matchesTool(name, [pattern])) return true;
        if (!pattern.startsWith('mcp__') && matchesTool(name, ['mcp__' + pattern])) return true;
    }
    return false;
}

module.exports = {
    DEFAULT_MODE_MCP,
    DEFAULT_MODE_TOOLS,
    MODE_NAMES,
    ensureModeTools,
    isMcpPattern,
    matchesMcpTool,
    matchesTool,
    readModeConfig,
    readModeMcp,
    readModeTools,
};
