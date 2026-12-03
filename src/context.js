const crypto = require('crypto');
const fs = require('fs');
const path = require('path');
const { MAX_FILE_BYTES } = require('./attachments');
const { buildToolManifest } = require('./tools');
const { DEFAULT_PROMPTS } = require('./prompts');
const { buildCoddySystemPrompt } = require('./coddy-prompt');

const CONTEXT_FILE_CAP = 512 * 1024;
const CONTEXT_TOTAL_CAP = 2 * 1024 * 1024;
const MAX_MEMORY_FILES = 40;
const MAX_PLAN_FILES = 8;

function safeName(value, fallback) {
    const name = path.basename(String(value || fallback).replace(/\\/g, '/'))
        .replace(/[\u0000-\u001f<>:"|?*]/g, '_')
        .replace(/[. ]+$/, '');
    return name || fallback;
}

function attachment(name, text, mimeType = 'text/plain') {
    const data = Buffer.from(String(text || ''), 'utf8');
    if (!data.length) throw new Error('Generated context attachment is empty: ' + name);
    if (data.length > MAX_FILE_BYTES) throw new Error('Generated context attachment exceeds the 32 MiB browser transfer limit: ' + name);
    return { name: safeName(name, 'context.txt'), mimeType, data };
}

function jsonAttachment(name, payload) {
    return attachment(name, JSON.stringify(payload, null, 2), 'application/json');
}

function readCapped(file) {
    try {
        const stat = fs.statSync(file);
        if (!stat.isFile()) return null;
        const data = fs.readFileSync(file);
        const truncated = data.length > CONTEXT_FILE_CAP;
        const text = data.subarray(0, CONTEXT_FILE_CAP).toString('utf8');
        return { text, truncated, size: data.length, mtimeMs: stat.mtimeMs };
    } catch {
        return null;
    }
}

function listFiles(root) {
    const files = [];
    if (!root) return files;
    const walk = (directory, depth) => {
        if (depth > 5 || files.length >= MAX_MEMORY_FILES) return;
        let entries;
        try {
            entries = fs.readdirSync(directory, { withFileTypes: true });
        } catch {
            return;
        }
        for (const entry of entries) {
            if (files.length >= MAX_MEMORY_FILES) return;
            const full = path.join(directory, entry.name);
            if (entry.isDirectory()) walk(full, depth + 1);
            else if (entry.isFile() && /\.(?:md|txt)$/i.test(entry.name)) files.push(full);
        }
    };
    walk(root, 0);
    return files.sort();
}

function projectContext(config, session) {
    const cwd = path.resolve(session.cwd || process.cwd());
    const files = [
        path.join(cwd, 'AGENTS.md'),
        path.join(cwd, 'AGENTS.override.md'),
        path.join(cwd, 'DESIGN.md'),
        ...listFiles(path.join(cwd, '.coddy', 'memory')),
    ];
    const parts = [];
    const sources = [];
    let bytes = 0;
    for (const file of files) {
        const item = readCapped(file);
        if (!item?.text.trim()) continue;
        const heading = '\n## ' + path.relative(cwd, file).replace(/\\/g, '/') + '\n';
        const body = item.text + (item.truncated ? '\n\n[Truncated at 512 KiB.]\n' : '');
        if (bytes + Buffer.byteLength(heading + body, 'utf8') > CONTEXT_TOTAL_CAP) {
            parts.push('\n## Context limit\n\nRemaining project files were omitted after the 2 MiB attachment budget was reached.\n');
            break;
        }
        parts.push(heading + body + '\n');
        bytes += Buffer.byteLength(heading + body, 'utf8');
        sources.push(path.relative(cwd, file).replace(/\\/g, '/'));
    }
    return {
        sources,
        attachment: parts.length ? attachment('coddy-project-context.md', parts.join(''), 'text/markdown') : null,
    };
}

function sessionPlans(config, session, runtime) {
    const sessionId = runtime.parentSessionId || session.parentSessionId || '';
    if (!sessionId || !/^[A-Za-z0-9_-]+$/.test(sessionId)) return [];
    const directory = path.join(config.home, 'sessions', sessionId, 'plans');
    let entries;
    try {
        entries = fs.readdirSync(directory, { withFileTypes: true });
    } catch {
        return [];
    }
    return entries
        .filter((entry) => entry.isFile() && entry.name.endsWith('.plan.md'))
        .map((entry) => ({ file: path.join(directory, entry.name), name: entry.name }))
        .map((entry) => ({ ...entry, ...readCapped(entry.file) }))
        .filter((entry) => entry.text?.trim())
        .sort((left, right) => right.mtimeMs - left.mtimeMs || left.name.localeCompare(right.name))
        .slice(0, MAX_PLAN_FILES)
        .map((entry) => ({
            name: entry.name,
            attachment: attachment('coddy-plan-' + entry.name, entry.text + (entry.truncated ? '\n\n[Truncated at 512 KiB.]\n' : ''), 'text/markdown'),
        }));
}

function attachmentSignature(item) {
    return crypto.createHash('sha256').update(item.data).digest('hex');
}

function contextSignature(attachments) {
    const hash = crypto.createHash('sha256');
    for (const item of attachments) {
        hash.update(item.name);
        hash.update('\0');
        hash.update(item.data);
        hash.update('\0');
    }
    return hash.digest('hex');
}

function buildContextAttachments({ config, session, tools = null, runtime = {}, prompts = DEFAULT_PROMPTS }) {
    const attachments = [];
    const project = projectContext(config, session);
    if (project.attachment) attachments.push(project.attachment);
    const plans = sessionPlans(config, session, runtime);
    for (const plan of plans) attachments.push(plan.attachment);
    // Coddy sends no system prompt over ACP (session/new carries only cwd and
    // mcpServers). Render Coddy's own template for this mode and send it to
    // Google, so the agent follows the same identity, rules and instructions.
    const systemPrompt = buildCoddySystemPrompt({ config, session, mode: session.mode || 'agent', tools: tools || [] });
    if (systemPrompt.text) {
        attachments.push(attachment('coddy-system-prompt.md', systemPrompt.text + '\n', 'text/markdown'));
    }
    const state = {
        mode: session.mode,
        cwd: session.cwd,
        goal: runtime.goal || null,
        todoPlan: runtime.todoPlan || [],
        planFiles: plans.map((plan) => plan.name),
        projectContextFiles: project.sources,
    };
    const hasState = Boolean(state.goal || state.todoPlan.length || state.planFiles.length);
    if (hasState) attachments.push(jsonAttachment('coddy-session-state.json', state));
    if (Array.isArray(tools)) attachments.push(jsonAttachment('gooddy-tools.json', buildToolManifest(tools, prompts)));
    const fingerprints = Object.fromEntries(attachments.map((item) => [item.name, attachmentSignature(item)]));
    return {
        attachments,
        fingerprints,
        signature: contextSignature(attachments),
        systemPrompt: { source: systemPrompt.source, chars: systemPrompt.text.length },
    };
}

function buildToolResultsAttachment(results, round, prompts = DEFAULT_PROMPTS) {
    return jsonAttachment('gooddy-tool-results-' + (Number(round) || 0) + '.json', {
        schemaVersion: 1,
        kind: 'gooddy-tool-results',
        instructions: [
            prompts.toolResultsRead,
            prompts.toolResultsFileInstructions,
            prompts.toolResultsContinue,
        ],
        results: results.map((result) => ({
            tool: result.call.id,
            arguments: result.call.arguments,
            ok: result.ok,
            result: result.output,
        })),
    });
}

module.exports = {
    attachment,
    buildContextAttachments,
    buildToolResultsAttachment,
    contextSignature,
    jsonAttachment,
};
