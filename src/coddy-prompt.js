const fs = require('fs');
const os = require('os');
const path = require('path');

const BUILTIN_DIR = path.join(__dirname, 'coddy-prompts');
const MODE_FILES = { agent: 'agent.md', plan: 'plan.md', ask: 'ask.md' };
const MAX_FILE = 64 * 1024;
const MAX_TOTAL = 192 * 1024;

function readCapped(file, cap = MAX_FILE) {
    try {
        const stat = fs.statSync(file);
        if (!stat.isFile()) return '';
        const data = fs.readFileSync(file);
        return data.subarray(0, Math.min(data.length, cap)).toString('utf8');
    } catch {
        return '';
    }
}

function unquote(value) {
    const text = String(value || '').trim();
    if ((text.startsWith('"') && text.endsWith('"')) || (text.startsWith("'") && text.endsWith("'"))) {
        return text.slice(1, -1);
    }
    return text;
}

function expandPath(value, home, cwd) {
    return String(value || '')
        .replace(/\$\{CODDY_HOME\}/gi, home)
        .replace(/\$\{CWD\}/gi, cwd)
        .replace(/^~(?=$|[\\/])/, os.homedir());
}

// Coddy's prompts section is small and flat, so a full YAML parser would add a
// dependency for four keys and a file list.
function readPromptSettings(configFile) {
    const settings = { dir: '', agent: 'agent.md', plan: 'plan.md', ask: 'ask.md', instructions: [] };
    let text = '';
    try {
        text = fs.readFileSync(configFile, 'utf8');
    } catch {
        return settings;
    }
    let inPrompts = false;
    let inInstructions = false;
    for (const raw of text.split(/\r?\n/)) {
        const line = raw.replace(/\s+#.*$/, '').trimEnd();
        if (!line.trim()) continue;
        if (/^prompts:\s*$/.test(line)) {
            inPrompts = true;
            inInstructions = false;
            continue;
        }
        if (inPrompts && /^\S/.test(line)) {
            inPrompts = false;
            inInstructions = false;
            continue;
        }
        if (!inPrompts) continue;
        const direct = /^\s{2,}(dir|agent_prompt|plan_prompt|ask_prompt):\s*(.*)$/.exec(line);
        if (direct) {
            const value = unquote(direct[2]);
            if (direct[1] === 'dir') settings.dir = value;
            else if (direct[1] === 'agent_prompt') settings.agent = value;
            else if (direct[1] === 'plan_prompt') settings.plan = value;
            else if (direct[1] === 'ask_prompt') settings.ask = value;
            continue;
        }
        if (/^\s{2,}instructions:\s*$/.test(line)) {
            inInstructions = true;
            continue;
        }
        if (inInstructions) {
            const item = /^\s{4,}-\s*(.*)$/.exec(line);
            if (item) settings.instructions.push(unquote(item[1]));
            else if (/^\s{2}\S/.test(line)) inInstructions = false;
        }
    }
    return settings;
}

function collectRules(config, session) {
    const home = config.home || path.join(os.homedir(), '.coddy');
    const cwd = session.cwd || process.cwd();
    const files = [
        path.join(home, 'AGENTS.md'),
        path.join(home, 'DESIGN.md'),
        path.join(cwd, 'AGENTS.md'),
        path.join(cwd, 'AGENTS.override.md'),
        path.join(cwd, 'DESIGN.md'),
    ];
    try {
        for (const entry of fs.readdirSync(path.join(home, 'rules'))) {
            if (entry.endsWith('.md')) files.push(path.join(home, 'rules', entry));
        }
    } catch {
        // No rules directory is a normal installation.
    }
    const seen = new Set();
    const parts = [];
    let total = 0;
    for (const file of files) {
        const real = path.resolve(file);
        if (seen.has(real)) continue;
        seen.add(real);
        const text = readCapped(real);
        if (!text.trim()) continue;
        const block = '### ' + path.basename(real) + '\n\n' + text.trim() + '\n';
        if (total + block.length > MAX_TOTAL) break;
        parts.push(block);
        total += block.length;
    }
    return parts.join('\n');
}

function collectInstructions(config, session, settings) {
    const home = config.home || path.join(os.homedir(), '.coddy');
    const cwd = session.cwd || process.cwd();
    const parts = [];
    let total = 0;
    for (const entry of settings.instructions) {
        const file = path.resolve(expandPath(entry, home, cwd));
        const text = readCapped(file);
        if (!text.trim()) continue;
        const block = '### ' + path.basename(file) + '\n\n' + text.trim() + '\n';
        if (total + block.length > MAX_TOTAL) break;
        parts.push(block);
        total += block.length;
    }
    return parts.join('\n');
}

function collectMemory(config, session) {
    const home = config.home || path.join(os.homedir(), '.coddy');
    const roots = [path.join(session.cwd || process.cwd(), '.coddy', 'memory'), path.join(home, 'memory')];
    const parts = [];
    let total = 0;
    const walk = (dir, depth) => {
        if (depth > 4 || parts.length >= 40) return;
        let entries;
        try {
            entries = fs.readdirSync(dir, { withFileTypes: true });
        } catch {
            return;
        }
        for (const entry of entries) {
            if (parts.length >= 40) return;
            const full = path.join(dir, entry.name);
            if (entry.isDirectory()) {
                walk(full, depth + 1);
                continue;
            }
            if (!entry.isFile() || !/\.(md|txt)$/i.test(entry.name)) continue;
            const text = readCapped(full, 32 * 1024);
            if (!text.trim()) continue;
            const block = '### ' + path.relative(dir, full) + '\n\n' + text.trim() + '\n';
            if (total + block.length > MAX_TOTAL) return;
            parts.push(block);
            total += block.length;
        }
    };
    for (const root of roots) walk(root, 0);
    return parts.join('\n');
}

function collectPlan(config, session) {
    const home = config.home || path.join(os.homedir(), '.coddy');
    const sessionId = session.parentSessionId || process.env.CODDY_SESSION_ID || session.id || '';
    if (!sessionId) return '';
    const dir = path.join(home, 'sessions', sessionId, 'plans');
    let entries;
    try {
        entries = fs.readdirSync(dir);
    } catch {
        return '';
    }
    const parts = [];
    let total = 0;
    for (const entry of entries.filter((name) => name.endsWith('.plan.md')).sort().slice(0, 8)) {
        const text = readCapped(path.join(dir, entry));
        if (!text.trim()) continue;
        const block = '### ' + entry + '\n\n' + text.trim() + '\n';
        if (total + block.length > MAX_TOTAL) break;
        parts.push(block);
        total += block.length;
    }
    return parts.join('\n');
}

// A small subset of Go text/template: {{.Field}}, {{if .Field}}, {{else}} and
// {{end}}. Coddy's templates use nothing else for the prompt body.
function renderGoTemplate(template, values = {}) {
    const parts = String(template || '').split(/(\{\{[^}]*\}\})/);
    const stack = [{ active: true, parent: true, condition: true }];
    const active = () => stack.every((frame) => frame.active);
    let out = '';
    for (const part of parts) {
        const match = /^\{\{\s*(.*?)\s*\}\}$/.exec(part);
        if (!match) {
            if (active()) out += part;
            continue;
        }
        const action = match[1];
        if (action.startsWith('if ')) {
            const name = action.slice(3).trim().replace(/^\./, '');
            const condition = Boolean(values[name]);
            const parent = active();
            stack.push({ active: parent && condition, parent, condition });
        } else if (action === 'else') {
            const frame = stack[stack.length - 1];
            if (frame) frame.active = frame.parent && !frame.condition;
        } else if (action === 'end') {
            if (stack.length > 1) stack.pop();
        } else if (action.startsWith('.')) {
            if (active()) {
                const name = action.slice(1);
                out += Object.prototype.hasOwnProperty.call(values, name) ? String(values[name] ?? '') : '';
            }
        }
    }
    return out;
}

/**
 * Coddy does not send its system prompt over ACP (session/new carries only cwd
 * and mcpServers). When the session has no prompt of its own, render Coddy's
 * own template for the current mode and fill it with the rules, instructions,
 * memory, plan and tool list that the provider already knows about.
 */
function buildCoddySystemPrompt({ config, session, mode = 'agent', tools = [] }) {
    const explicit = String(session.systemPrompt || '').trim();
    if (explicit) return { text: explicit, source: 'session' };
    const home = config.home || path.join(os.homedir(), '.coddy');
    const cwd = session.cwd || process.cwd();
    const settings = readPromptSettings(config.configFile);
    const dir = expandPath(settings.dir, home, cwd);
    const fileName = settings[mode] || settings.agent || 'agent.md';
    const custom = dir ? path.join(dir, fileName) : '';
    const customText = custom ? readCapped(custom) : '';
    const builtinName = MODE_FILES[mode] || MODE_FILES.agent;
    const template = customText || readCapped(path.join(BUILTIN_DIR, builtinName)) || readCapped(path.join(BUILTIN_DIR, MODE_FILES.agent));
    if (!template.trim()) return { text: '', source: 'none' };
    const plan = collectPlan(config, session);
    const values = {
        CWD: cwd,
        UTCNow: new Date().toISOString(),
        Rules: collectRules(config, session),
        Instructions: collectInstructions(config, session, settings),
        Memory: collectMemory(config, session),
        PlanContext: plan,
        TodoList: plan,
        Tools: tools.map((entry) => '- ' + entry.id + ': ' + String(entry.tool?.description || '')).join('\n'),
        Skills: '',
        Subagents: '',
        SubagentRole: '',
        ModelSwitch: false,
        BackgroundWake: false,
        DiscardedPlans: '',
    };
    let text = renderGoTemplate(template, values).replace(/\n{3,}/g, '\n\n').trim();
    // The built-in Agent template has no {{.Tools}} slot, but Coddy's prompt
    // includes the tool list. Append it when the template did not print it.
    if (values.Tools && !text.includes(values.Tools)) {
        text += '\n\n## Available tools\n\n' + values.Tools;
    }
    return { text, source: customText ? 'template:' + custom : 'builtin:' + builtinName };
}

module.exports = { buildCoddySystemPrompt, readPromptSettings, renderGoTemplate };
