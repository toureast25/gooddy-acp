// Coddy keeps long-term memory as markdown: ${CODDY_HOME}/memory for the user
// and <workspace>/.coddy/memory for the project. Coddy's own memory subagent
// reads and writes those exact files, so the tools here are a second front door
// to the same store, not a parallel one.

const fsp = require('fs/promises');
const os = require('os');
const path = require('path');

const MAX_FILE_BYTES = 2 * 1024 * 1024;
const MAX_FILES = 2000;
const MAX_RESULTS = 200;
const MAX_DEPTH = 8;

function memoryRoots(session, config) {
    const cwd = path.resolve(session?.cwd || process.cwd());
    const home = path.resolve(config?.home || path.join(os.homedir(), '.coddy'));
    return {
        project: path.join(cwd, '.coddy', 'memory'),
        global: path.join(home, 'memory'),
    };
}

function scopeEntry(roots, scope) {
    if (scope === 'all') throw new Error('scope all is only valid for list and search; use project or global for this action');
    if (!Object.hasOwn(roots, scope)) throw new Error('scope must be project, global or all, got: ' + scope);
    return roots[scope];
}

function relativePath(root, absolute) {
    return path.relative(root, absolute).replace(/\\/g, '/');
}

function targetPath(root, value) {
    const raw = String(value || '').replace(/\\/g, '/').trim();
    if (!raw) throw new Error('path is required');
    const absolute = path.resolve(root, raw);
    const relative = path.relative(root, absolute);
    if (!relative || relative.startsWith('..') || path.isAbsolute(relative)) {
        throw new Error('path must name a file inside the memory root, got: ' + raw);
    }
    return absolute;
}

function decodeText(buffer) {
    if (buffer.length >= 3 && buffer[0] === 0xef && buffer[1] === 0xbb && buffer[2] === 0xbf) {
        return buffer.subarray(3).toString('utf8');
    }
    return buffer.toString('utf8');
}

async function listFiles(root) {
    const files = [];
    const stack = [{ dir: root, depth: 0 }];
    while (stack.length && files.length < MAX_FILES) {
        const { dir, depth } = stack.pop();
        let entries;
        try {
            entries = await fsp.readdir(dir, { withFileTypes: true });
        } catch {
            continue;
        }
        for (const entry of entries) {
            if (files.length >= MAX_FILES) break;
            const full = path.join(dir, entry.name);
            if (entry.isSymbolicLink()) continue;
            if (entry.isDirectory()) {
                if (depth < MAX_DEPTH) stack.push({ dir: full, depth: depth + 1 });
                continue;
            }
            if (entry.isFile() && /\.(?:md|txt)$/i.test(entry.name)) files.push(full);
        }
    }
    return files.sort();
}

function memoryTool(session, config) {
    const roots = memoryRoots(session, config);
    return {
        id: 'memory',
        tool: {
            name: 'memory',
            description: 'Long-term memory shared with Coddy: markdown notes about the user (scope=global) and this project (scope=project). Use search or list to recall what is already known, read to open a note, save to record a durable fact the user asks you to remember, and delete or save with mode=replace to keep the store tidy. Project memory is usually already in the context attachment; do not duplicate it.',
            inputSchema: {
                type: 'object',
                properties: {
                    action: { type: 'string', enum: ['list', 'search', 'read', 'save', 'mkdir', 'delete'], description: 'Operation to perform.' },
                    scope: { type: 'string', enum: ['project', 'global', 'all'], description: 'Memory store: project (this workspace, default), global (every project) or all (both, for list and search only).' },
                    path: { type: 'string', description: 'Note path inside the memory root, for example preferences/language.md. Required for read, save, mkdir and delete.' },
                    query: { type: 'string', description: 'Plain text or regular expression for search. Required for search.' },
                    content: { type: 'string', description: 'Note text for save. Required for save.' },
                    mode: { type: 'string', enum: ['replace', 'append'], description: 'save behaviour: replace overwrites the note (default), append adds to its end.' },
                },
                required: ['action'],
                additionalProperties: false,
            },
        },
        async handler(args) {
            const action = String(args.action || '').trim();
            const scope = String(args.scope || 'project').trim();
            if (action === 'search') {
                const query = String(args.query || '');
                if (!query.trim()) throw new Error('query is required for search');
                let regex;
                try {
                    regex = new RegExp(query, 'i');
                } catch {
                    regex = new RegExp(query.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'), 'i');
                }
                const matches = [];
                const entries = scope === 'all' ? ['project', 'global'] : [scope];
                for (const name of entries) {
                    const root = scopeEntry(roots, name);
                    for (const file of await listFiles(root)) {
                        if (matches.length >= MAX_RESULTS) break;
                        let buffer;
                        try {
                            const info = await fsp.stat(file);
                            if (info.size > MAX_FILE_BYTES) continue;
                            buffer = await fsp.readFile(file);
                        } catch {
                            continue;
                        }
                        const lines = decodeText(buffer).replace(/\r\n?/g, '\n').split('\n');
                        for (let index = 0; index < lines.length && matches.length < MAX_RESULTS; index++) {
                            if (!regex.test(lines[index])) continue;
                            matches.push(name + ':' + relativePath(root, file) + ':' + (index + 1) + ': ' + lines[index].trim().slice(0, 300));
                        }
                    }
                }
                if (!matches.length) return 'No memory entries match /' + query + '/ in ' + (scope === 'all' ? 'project and global memory' : scope + ' memory') + '.';
                return 'Found ' + matches.length + ' matching line(s):\n' + matches.join('\n');
            }
            if (action === 'list') {
                const entries = scope === 'all' ? ['project', 'global'] : [scope];
                const lines = [];
                for (const name of entries) {
                    const root = scopeEntry(roots, name);
                    const files = await listFiles(root);
                    if (!files.length) {
                        lines.push(name + ': (empty) ' + root);
                        continue;
                    }
                    lines.push(name + ': ' + files.length + ' note(s) in ' + root);
                    for (const file of files) {
                        const info = await fsp.stat(file).catch(() => null);
                        lines.push('  ' + relativePath(root, file) + (info ? ' (' + info.size + ' bytes)' : ''));
                    }
                }
                return lines.join('\n');
            }
            if (action === 'read') {
                const root = scopeEntry(roots, scope);
                const file = targetPath(root, args.path);
                let stat;
                try {
                    stat = await fsp.stat(file);
                } catch (error) {
                    throw new Error('cannot open ' + scope + ':' + relativePath(root, file) + ': ' + error.message);
                }
                if (!stat.isFile()) throw new Error(scope + ':' + relativePath(root, file) + ' is not a file');
                if (stat.size > MAX_FILE_BYTES) throw new Error('note exceeds ' + MAX_FILE_BYTES + ' bytes');
                const text = decodeText(await fsp.readFile(file));
                return '[' + scope + ':' + relativePath(root, file) + ']\n' + text.replace(/\s+$/, '');
            }
            if (action === 'save') {
                const root = scopeEntry(roots, scope);
                const file = targetPath(root, args.path);
                const content = String(args.content ?? '');
                if (!content.trim()) throw new Error('content is required for save');
                const mode = args.mode === 'append' ? 'append' : 'replace';
                await fsp.mkdir(path.dirname(file), { recursive: true });
                if (mode === 'append') {
                    const existing = await fsp.readFile(file, 'utf8').catch(() => '');
                    const prefix = existing && !existing.endsWith('\n') ? '\n' : '';
                    await fsp.appendFile(file, prefix + content.replace(/\s+$/, '') + '\n', 'utf8');
                } else {
                    await fsp.writeFile(file, content.replace(/\s+$/, '') + '\n', 'utf8');
                }
                return 'Saved ' + mode + ' ' + scope + ':' + relativePath(root, file);
            }
            if (action === 'mkdir') {
                const root = scopeEntry(roots, scope);
                const directory = path.resolve(root, String(args.path || '').replace(/\\/g, '/'));
                const relative = path.relative(root, directory);
                if (!relative || relative.startsWith('..') || path.isAbsolute(relative)) throw new Error('path must be a folder inside the memory root');
                await fsp.mkdir(directory, { recursive: true });
                return 'Created folder ' + scope + ':' + relativePath(root, directory);
            }
            if (action === 'delete') {
                const root = scopeEntry(roots, scope);
                const file = targetPath(root, args.path);
                const stat = await fsp.stat(file).catch(() => null);
                if (!stat) throw new Error('no such note: ' + scope + ':' + relativePath(root, file));
                if (!stat.isFile()) throw new Error('delete works on files only, not folders: ' + scope + ':' + relativePath(root, file));
                await fsp.unlink(file);
                return 'Deleted ' + scope + ':' + relativePath(root, file);
            }
            throw new Error('unknown memory action: ' + action + ' (use list, search, read, save, mkdir or delete)');
        },
    };
}

function createMemoryTools(session, config = {}) {
    return [memoryTool(session, config)];
}

module.exports = { createMemoryTools, memoryRoots };
