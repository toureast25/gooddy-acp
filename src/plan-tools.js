// Plans are Coddy's own markdown files: ${CODDY_HOME}/sessions/<session>/plans.
// Coddy writes them from plan mode and attaches them to the session context;
// this tool lets gooddy read the same files and update them in place, so the
// plan the user sees in Coddy stays the source of truth.

const fsp = require('fs/promises');
const path = require('path');

const MAX_PLAN_BYTES = 512 * 1024;

function plansRoot(config, sessionId) {
    if (!sessionId || !/^[A-Za-z0-9_-]+$/.test(sessionId)) return '';
    return path.join(config.home, 'sessions', sessionId, 'plans');
}

function planName(value) {
    const raw = String(value || '').trim().replace(/\\/g, '/');
    if (!raw) throw new Error('name is required');
    if (raw.includes('/') || raw === '.' || raw === '..') {
        throw new Error('name must be a file name inside the plans folder, not a path: ' + raw);
    }
    const name = raw.endsWith('.plan.md') ? raw : raw + '.plan.md';
    if (/[\u0000-\u001f<>:"|?*]/.test(name)) throw new Error('name contains characters not allowed in a plan file: ' + raw);
    return name;
}

function planPath(root, name) {
    return path.join(root, name);
}

function displayName(name) {
    return String(name || '').replace(/\.plan\.md$/i, '');
}

function planTool(session, config, options = {}) {
    // Coddy does not hand its session id to the provider, so the bundles are
    // discovered from the local API the first time a plan action needs them.
    async function parentId() {
        if (session.parentSessionId) return session.parentSessionId;
        if (typeof options.resolveSessionId !== 'function') return '';
        try {
            const id = await options.resolveSessionId();
            if (id) session.parentSessionId = id;
            return id;
        } catch {
            return '';
        }
    }

    return {
        id: 'plan',
        tool: {
            name: 'plan',
            description: 'Read and update the user\'s Coddy plan for this session. Actions: list (see plan files), read (open one), write (replace it), append (add to the end), delete. The plan is markdown that the user also sees in Coddy, so keep it current when the task changes: read it before editing and write the whole updated plan, not a fragment.',
            inputSchema: {
                type: 'object',
                properties: {
                    action: { type: 'string', enum: ['list', 'read', 'write', 'append', 'delete'], description: 'Operation to perform. Use list when you do not know the plan name.' },
                    name: { type: 'string', description: 'Plan file name, with or without the .plan.md suffix. Required except for list.' },
                    content: { type: 'string', description: 'Full markdown for write, or the addition for append. Required for write and append.' },
                },
                required: ['action'],
                additionalProperties: false,
            },
        },
        async handler(args) {
            const action = String(args.action || '').trim();
            if (action === 'list') {
                const root = plansRoot(config, await parentId());
                if (!root) return 'Plan files are unavailable: this session has no Coddy parent session id.';
                let entries;
                try {
                    entries = await fsp.readdir(root, { withFileTypes: true });
                } catch {
                    return 'No plans yet in ' + root;
                }
                const files = [];
                for (const entry of entries) {
                    if (!entry.isFile() || !/\.plan\.md$/i.test(entry.name)) continue;
                    const info = await fsp.stat(path.join(root, entry.name)).catch(() => null);
                    if (info) files.push({ name: entry.name, size: info.size, mtime: info.mtimeMs });
                }
                if (!files.length) return 'No plans yet in ' + root;
                files.sort((left, right) => right.mtime - left.mtime || left.name.localeCompare(right.name));
                return 'Plans in ' + root + ':\n' + files
                    .map((file) => '  ' + file.name + ' (' + file.size + ' bytes, ' + new Date(file.mtime).toISOString() + ')')
                    .join('\n');
            }

            const root = plansRoot(config, await parentId());
            if (!root) throw new Error('plan files are unavailable: this session has no Coddy parent session id');
            const name = planName(args.name);
            const file = planPath(root, name);
            const shown = displayName(name);

            if (action === 'read') {
                let info;
                try {
                    info = await fsp.stat(file);
                } catch (error) {
                    throw new Error('cannot open plan "' + shown + '": ' + error.message + '. Use action list to see available plans.');
                }
                if (!info.isFile()) throw new Error('plan "' + shown + '" is not a file');
                if (info.size > MAX_PLAN_BYTES) throw new Error('plan "' + shown + '" exceeds ' + MAX_PLAN_BYTES + ' bytes');
                const text = await fsp.readFile(file, 'utf8');
                return '[plan:' + name + ']\n' + text.replace(/\s+$/, '');
            }

            if (action === 'write' || action === 'append') {
                const content = String(args.content ?? '');
                if (!content.trim()) throw new Error('content is required for ' + action);
                const bytes = Buffer.byteLength(content, 'utf8');
                if (bytes > MAX_PLAN_BYTES) throw new Error('plan content exceeds ' + MAX_PLAN_BYTES + ' bytes');
                await fsp.mkdir(root, { recursive: true });
                if (action === 'append') {
                    const existing = await fsp.readFile(file, 'utf8').catch(() => '');
                    const prefix = existing && !existing.endsWith('\n') ? '\n' : '';
                    await fsp.appendFile(file, prefix + content.replace(/\s+$/, '') + '\n', 'utf8');
                    return 'Appended to plan "' + shown + '" (' + name + ').';
                }
                await fsp.writeFile(file, content.replace(/\s+$/, '') + '\n', 'utf8');
                return 'Updated plan "' + shown + '" (' + name + ').';
            }

            if (action === 'delete') {
                const info = await fsp.stat(file).catch(() => null);
                if (!info) throw new Error('no such plan: ' + shown);
                if (!info.isFile()) throw new Error('delete works on plan files only: ' + shown);
                await fsp.unlink(file);
                return 'Deleted plan "' + shown + '".';
            }

            throw new Error('unknown plan action: ' + action + ' (use list, read, write, append or delete)');
        },
    };
}

function createPlanTools(session, config = {}, options = {}) {
    return [planTool(session, config, options)];
}

module.exports = { createPlanTools, plansRoot };
