const fs = require('fs');
const fsp = require('fs/promises');
const os = require('os');
const path = require('path');
const { spawn } = require('child_process');

const DEFAULT_READ_LINES = 300;
const MAX_READ_LINES = 2000;
const MAX_READ_BYTES = 400 * 1024;
const DEFAULT_GREP_RESULTS = 100;
const MAX_GREP_RESULTS = 500;
const MAX_GREP_FILE_BYTES = 2 * 1024 * 1024;
const MAX_GREP_DEPTH = 20;
const MAX_GREP_FILES = 20000;
const DEFAULT_GLOB_RESULTS = 200;
const MAX_GLOB_RESULTS = 2000;
const DEFAULT_TREE_DEPTH = 2;
const MAX_TREE_DEPTH = 6;
const DEFAULT_TREE_ENTRIES = 400;
const MAX_TREE_ENTRIES = 2000;
const MAX_COMMAND_OUTPUT = 200 * 1024;
const DEFAULT_COMMAND_TIMEOUT_MS = 120000;
const MAX_COMMAND_TIMEOUT_MS = 600000;
const SKIP_DIRS = new Set(['.git', 'node_modules', 'vendor', 'dist', 'build', 'coverage', '.venv', '__pycache__', '.idea', '.vscode']);

function abortError() {
    return Object.assign(new Error('Operation cancelled'), { name: 'AbortError' });
}

function relativeToCwd(cwd, absolute) {
    const relative = path.relative(cwd, absolute);
    return (relative || '.').replace(/\\/g, '/');
}

// Resolves a model-supplied path against the session workspace. Absolute
// paths are honoured; ordinary relative paths start at the workspace root.
function resolvePath(cwd, value, fallback = '') {
    const raw = String(value ?? '').trim() || fallback;
    if (!raw) return cwd;
    const expanded = raw === '~' || raw.startsWith('~/') || raw.startsWith('~\\')
        ? path.join(os.homedir(), raw.slice(1))
        : raw;
    return path.resolve(cwd, expanded);
}

function decodeText(buffer) {
    if (buffer.length >= 3 && buffer[0] === 0xef && buffer[1] === 0xbb && buffer[2] === 0xbf) {
        return buffer.subarray(3).toString('utf8');
    }
    if (buffer.length >= 2 && buffer[0] === 0xff && buffer[1] === 0xfe) {
        return buffer.subarray(2).toString('utf16le');
    }
    if (buffer.length >= 2 && buffer[0] === 0xfe && buffer[1] === 0xff) {
        const swapped = Buffer.from(buffer.subarray(2));
        swapped.swap16();
        return swapped.toString('utf16le');
    }
    return buffer.toString('utf8');
}

function looksBinary(buffer) {
    const sample = buffer.subarray(0, 8192);
    return sample.includes(0);
}

function splitLines(text) {
    return text.replace(/\r\n/g, '\n').replace(/\r/g, '\n').split('\n');
}

function readTool(cwd) {
    return {
        id: 'read',
        tool: {
            name: 'read',
            description: 'Read a text file from the workspace as numbered lines, paging with offset and limit. Use when the path is already known and you need the content or a specific range. To find a file, a symbol or every occurrence of text, use grep instead.',
            inputSchema: {
                type: 'object',
                properties: {
                    path: { type: 'string', description: 'File path, relative to the workspace root or absolute.' },
                    offset: { type: 'integer', minimum: 1, description: 'First line to return, 1-based. Default 1.' },
                    limit: { type: 'integer', minimum: 1, maximum: MAX_READ_LINES, description: 'Maximum number of lines. Default ' + DEFAULT_READ_LINES + '.' },
                },
                required: ['path'],
                additionalProperties: false,
            },
        },
        async handler(args) {
            const file = resolvePath(cwd, args.path);
            let stat;
            try {
                stat = await fsp.stat(file);
            } catch (error) {
                throw new Error('cannot open ' + relativeToCwd(cwd, file) + ': ' + error.message);
            }
            if (stat.isDirectory()) {
                throw new Error(relativeToCwd(cwd, file) + ' is a directory. Use grep to search inside it or run_command to list it.');
            }
            if (!stat.isFile()) throw new Error(relativeToCwd(cwd, file) + ' is not a regular file');
            const buffer = await fsp.readFile(file);
            if (looksBinary(buffer)) throw new Error(relativeToCwd(cwd, file) + ' looks binary (' + stat.size + ' bytes)');
            const decoded = decodeText(buffer);
            const lines = splitLines(decoded);
            if (lines.length > 1 && lines[lines.length - 1] === '' && /\n$/.test(decoded)) lines.pop();
            const total = lines.length;
            const offset = Math.max(Number(args.offset) || 1, 1);
            if (offset > total) return 'File ' + relativeToCwd(cwd, file) + ' has ' + total + ' line(s); nothing at offset ' + offset + '.';
            const limit = Math.min(Math.max(Number(args.limit) || DEFAULT_READ_LINES, 1), MAX_READ_LINES);
            const output = [];
            let bytes = 0;
            for (let index = offset - 1; index < lines.length && output.length < limit; index++) {
                const numbered = (index + 1) + ': ' + lines[index];
                bytes += Buffer.byteLength(numbered, 'utf8') + 1;
                if (bytes > MAX_READ_BYTES) break;
                output.push(numbered);
            }
            if (!output.length) return 'File ' + relativeToCwd(cwd, file) + ' has ' + total + ' line(s); nothing at offset ' + offset + '.';
            let text = output.join('\n');
            const last = offset + output.length - 1;
            if (last < total) {
                text += '\n... [' + relativeToCwd(cwd, file) + ': lines ' + offset + '-' + last + ' of ' + total + '; continue with offset=' + (last + 1) + ']';
            }
            return text;
        },
    };
}

function globToRegExp(pattern) {
    let regex = '^';
    for (let index = 0; index < pattern.length; index++) {
        const char = pattern[index];
        if (char === '*') {
            if (pattern[index + 1] === '*') {
                index++;
                if (pattern[index + 1] === '/') {
                    index++;
                    regex += '(?:.*/)?';
                } else {
                    regex += '.*';
                }
            } else {
                regex += '[^/]*';
            }
        } else if (char === '?') {
            regex += '[^/]';
        } else {
            regex += char.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
        }
    }
    return new RegExp(regex + '$');
}

function includeMatcher(include) {
    const raw = String(include || '').trim().replace(/\\/g, '/');
    if (!raw) return () => true;
    const source = raw.replace(/^\.?\//, '');
    if (/[*?]/.test(source)) {
        const regex = globToRegExp(source);
        return (relative) => regex.test(relative) || regex.test(path.posix.basename(relative));
    }
    return (relative) => relative.includes(source) || path.posix.basename(relative).includes(source);
}

async function collectFiles(root, include, signal) {
    const files = [];
    const stack = [{ dir: root, depth: 0 }];
    const matcher = includeMatcher(include);
    while (stack.length && files.length < MAX_GREP_FILES) {
        if (signal?.aborted) throw abortError();
        const { dir, depth } = stack.pop();
        let entries;
        try {
            entries = await fsp.readdir(dir, { withFileTypes: true });
        } catch {
            continue;
        }
        for (const entry of entries) {
            const full = path.join(dir, entry.name);
            if (entry.isSymbolicLink()) continue;
            if (entry.isDirectory()) {
                if (depth < MAX_GREP_DEPTH && !SKIP_DIRS.has(entry.name)) stack.push({ dir: full, depth: depth + 1 });
                continue;
            }
            if (!entry.isFile()) continue;
            const relative = path.relative(root, full).replace(/\\/g, '/');
            if (matcher(relative)) files.push(full);
            if (files.length >= MAX_GREP_FILES) break;
        }
    }
    return files;
}

function globTool(cwd) {
    return {
        id: 'glob',
        tool: {
            name: 'glob',
            description: 'Find files by a glob pattern such as **/*.bsl, src/**/*.js or *.md and return their paths. Use when you know part of a name or an extension but not the folder; use grep when you need file contents, and print_tree when you need the shape of one folder.',
            inputSchema: {
                type: 'object',
                properties: {
                    pattern: { type: 'string', description: 'Glob to match, for example **/*.bsl. ** crosses folders, * stays inside one name.' },
                    path: { type: 'string', description: 'Folder to search. Defaults to the workspace root.' },
                    max_results: { type: 'integer', minimum: 1, maximum: MAX_GLOB_RESULTS, description: 'Maximum paths to return. Default ' + DEFAULT_GLOB_RESULTS + '.' },
                },
                required: ['pattern'],
                additionalProperties: false,
            },
        },
        async handler(args, signal) {
            const pattern = String(args.pattern || '').trim();
            if (!pattern) throw new Error('pattern is empty');
            const root = resolvePath(cwd, args.path);
            let stat;
            try {
                stat = await fsp.stat(root);
            } catch (error) {
                throw new Error('cannot open ' + relativeToCwd(cwd, root) + ': ' + error.message);
            }
            if (!stat.isDirectory()) throw new Error(relativeToCwd(cwd, root) + ' is not a directory. glob searches inside a folder.');
            const maxResults = Math.min(Math.max(Number(args.max_results) || DEFAULT_GLOB_RESULTS, 1), MAX_GLOB_RESULTS);
            const files = await collectFiles(root, pattern, signal);
            if (!files.length) return 'No files match "' + pattern + '" in ' + relativeToCwd(cwd, root) + '.';
            files.sort((left, right) => left.localeCompare(right));
            const shown = files.slice(0, maxResults).map((file) => relativeToCwd(cwd, file));
            const header = 'Found ' + files.length + ' file(s) matching "' + pattern + '" in ' + relativeToCwd(cwd, root)
                + (files.length > shown.length ? ' (showing ' + shown.length + ')' : '') + ':';
            return [header, ...shown].join('\n');
        },
    };
}

function treeTool(cwd) {
    return {
        id: 'print_tree',
        tool: {
            name: 'print_tree',
            description: 'Print the directory tree of one folder down to a chosen depth. Use to learn a project layout in one call; use glob to find paths by pattern and grep to search file contents. Skips .git, node_modules, vendor and other build folders.',
            inputSchema: {
                type: 'object',
                properties: {
                    path: { type: 'string', description: 'Folder to print. Defaults to the workspace root.' },
                    depth: { type: 'integer', minimum: 1, maximum: MAX_TREE_DEPTH, description: 'How many folder levels to show. Default ' + DEFAULT_TREE_DEPTH + '.' },
                    max_entries: { type: 'integer', minimum: 1, maximum: MAX_TREE_ENTRIES, description: 'Maximum rows to print. Default ' + DEFAULT_TREE_ENTRIES + '.' },
                },
                additionalProperties: false,
            },
        },
        async handler(args, signal) {
            const root = resolvePath(cwd, args.path);
            let stat;
            try {
                stat = await fsp.stat(root);
            } catch (error) {
                throw new Error('cannot open ' + relativeToCwd(cwd, root) + ': ' + error.message);
            }
            if (!stat.isDirectory()) return relativeToCwd(cwd, root);
            const depth = Math.min(Math.max(Number(args.depth) || DEFAULT_TREE_DEPTH, 1), MAX_TREE_DEPTH);
            const maxEntries = Math.min(Math.max(Number(args.max_entries) || DEFAULT_TREE_ENTRIES, 1), MAX_TREE_ENTRIES);
            const lines = [relativeToCwd(cwd, root) + '/'];
            let printed = 0;
            let truncated = false;

            async function walk(dir, prefix, level) {
                if (truncated || level > depth) return;
                if (signal?.aborted) throw abortError();
                let entries;
                try {
                    entries = await fsp.readdir(dir, { withFileTypes: true });
                } catch {
                    return;
                }
                entries = entries
                    .filter((entry) => !entry.isSymbolicLink())
                    .filter((entry) => !(entry.isDirectory() && SKIP_DIRS.has(entry.name)))
                    .sort((left, right) => {
                        if (left.isDirectory() !== right.isDirectory()) return left.isDirectory() ? -1 : 1;
                        return left.name.localeCompare(right.name);
                    });
                for (let index = 0; index < entries.length; index++) {
                    if (printed >= maxEntries) {
                        truncated = true;
                        return;
                    }
                    const entry = entries[index];
                    const last = index === entries.length - 1;
                    lines.push(prefix + (last ? '└─ ' : '├─ ') + entry.name + (entry.isDirectory() ? '/' : ''));
                    printed++;
                    if (entry.isDirectory()) {
                        await walk(path.join(dir, entry.name), prefix + (last ? '   ' : '│  '), level + 1);
                    }
                }
            }

            await walk(root, '', 1);
            if (truncated) lines.push('... (truncated at ' + maxEntries + ' entries)');
            return lines.join('\n');
        },
    };
}

function grepTool(cwd) {
    return {
        id: 'grep',
        tool: {
            name: 'grep',
            description: 'Search file contents with a JavaScript regular expression and return matching path:line: text rows. Use to locate files, definitions, symbols or usages, or any text whose location you do not know; one call covers many files, so start here for "where is X". Narrow with include (for example *.bsl) and path. Skips binary files, .git, node_modules and vendor.',
            inputSchema: {
                type: 'object',
                properties: {
                    pattern: { type: 'string', description: 'JavaScript regular expression to search for.' },
                    path: { type: 'string', description: 'File or directory to search. Defaults to the workspace root.' },
                    include: { type: 'string', description: 'Only search paths matching this glob or substring, for example *.bsl or **/*.js.' },
                    case_sensitive: { type: 'boolean', description: 'Match case-sensitively. Default false.' },
                    max_results: { type: 'integer', minimum: 1, maximum: MAX_GREP_RESULTS, description: 'Maximum matching lines. Default ' + DEFAULT_GREP_RESULTS + '.' },
                },
                required: ['pattern'],
                additionalProperties: false,
            },
        },
        async handler(args, signal) {
            let regex;
            try {
                regex = new RegExp(String(args.pattern), args.case_sensitive === true ? '' : 'i');
            } catch (error) {
                throw new Error('invalid regular expression: ' + error.message);
            }
            const target = resolvePath(cwd, args.path);
            const root = path.resolve(cwd);
            const maxResults = Math.min(Math.max(Number(args.max_results) || DEFAULT_GREP_RESULTS, 1), MAX_GREP_RESULTS);
            let stat;
            try {
                stat = await fsp.stat(target);
            } catch (error) {
                throw new Error('cannot open ' + relativeToCwd(root, target) + ': ' + error.message);
            }
            const files = stat.isFile() ? [target] : await collectFiles(target, args.include, signal);
            const matches = [];
            let filesWithMatches = 0;
            let scanned = 0;
            for (const file of files) {
                if (signal?.aborted) throw abortError();
                if (matches.length >= maxResults) break;
                let buffer;
                try {
                    const info = await fsp.stat(file);
                    if (!info.isFile() || info.size > MAX_GREP_FILE_BYTES) continue;
                    buffer = await fsp.readFile(file);
                } catch {
                    continue;
                }
                if (looksBinary(buffer)) continue;
                scanned++;
                const relative = relativeToCwd(root, file);
                let found = false;
                const lines = splitLines(decodeText(buffer));
                for (let index = 0; index < lines.length && matches.length < maxResults; index++) {
                    if (!regex.test(lines[index])) continue;
                    if (!found) { filesWithMatches++; found = true; }
                    const text = lines[index].replace(/\s+$/, '');
                    matches.push(relative + ':' + (index + 1) + ': ' + (text.length > 300 ? text.slice(0, 300) + '…' : text));
                }
            }
            if (!matches.length) {
                return 'No matches for /' + args.pattern + '/ in ' + relativeToCwd(root, target) + ' (' + scanned + ' file(s) searched).';
            }
            const header = 'Found ' + matches.length + ' match(es) in ' + filesWithMatches + ' file(s) of ' + scanned + ' searched'
                + (matches.length >= maxResults ? ' (limit reached)' : '') + ':';
            return [header, ...matches].join('\n');
        },
    };
}

function writeTool(cwd) {
    return {
        id: 'write',
        tool: {
            name: 'write',
            description: 'Create or fully overwrite a text file, creating parent directories when needed. Use when you know the complete new content. To change part of an existing file, read it, then write the whole updated content; use run_command for moves, copies and deletions.',
            inputSchema: {
                type: 'object',
                properties: {
                    path: { type: 'string', description: 'File path, relative to the workspace root or absolute.' },
                    content: { type: 'string', description: 'Full new file content.' },
                },
                required: ['path', 'content'],
                additionalProperties: false,
            },
        },
        async handler(args) {
            const file = resolvePath(cwd, args.path);
            const content = String(args.content ?? '');
            await fsp.mkdir(path.dirname(file), { recursive: true });
            await fsp.writeFile(file, content, 'utf8');
            return 'Wrote ' + Buffer.byteLength(content, 'utf8') + ' bytes to ' + relativeToCwd(cwd, file);
        },
    };
}

function runPowerShell(command, options, signal) {
    const script = path.join(os.tmpdir(), 'gooddy-command-' + process.pid + '-' + Date.now() + '.ps1');
    const body = [
        '[Console]::OutputEncoding = [System.Text.Encoding]::UTF8',
        '$OutputEncoding = [System.Text.Encoding]::UTF8',
        command,
        '',
    ].join('\r\n');
    fs.writeFileSync(script, Buffer.concat([Buffer.from([0xef, 0xbb, 0xbf]), Buffer.from(body, 'utf8')]));
    const child = spawn('powershell.exe', ['-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-File', script], {
        cwd: options.cwd,
        windowsHide: true,
    });
    child.once('close', () => { try { fs.unlinkSync(script); } catch {} });
    return child;
}

function runShell(command, options, signal) {
    if (process.platform === 'win32') return runPowerShell(command, options, signal);
    return spawn(process.env.SHELL || '/bin/sh', ['-lc', command], { cwd: options.cwd });
}

function runCommandTool(cwd, config) {
    const defaultTimeout = Number(config.commandTimeoutMs) || DEFAULT_COMMAND_TIMEOUT_MS;
    return {
        id: 'run_command',
        tool: {
            name: 'run_command',
            description: 'Run one shell command in the workspace and return its exit code, stdout and stderr. On Windows the command runs in Windows PowerShell 5.1. Use for everything that is not viewing, searching or writing a single text file: list directories, run tests, builds, git or npm, install packages, move, copy or delete files, inspect the environment or drive a multi-step script. Prefer read, grep and write when they do the job in fewer steps.',
            inputSchema: {
                type: 'object',
                properties: {
                    command: { type: 'string', description: 'Command line to execute. One command; use ; to chain statements.' },
                    cwd: { type: 'string', description: 'Working directory, relative to the workspace root or absolute. Defaults to the workspace root.' },
                    timeout_ms: { type: 'integer', minimum: 1000, maximum: MAX_COMMAND_TIMEOUT_MS, description: 'Kill the command after this many milliseconds. Default ' + defaultTimeout + '.' },
                },
                required: ['command'],
                additionalProperties: false,
            },
        },
        async handler(args, signal) {
            const command = String(args.command || '').trim();
            if (!command) throw new Error('command is empty');
            const workdir = resolvePath(cwd, args.cwd);
            const info = await fsp.stat(workdir).catch(() => null);
            if (!info?.isDirectory()) throw new Error('working directory does not exist: ' + relativeToCwd(cwd, workdir));
            const timeout = Math.min(Math.max(Number(args.timeout_ms) || defaultTimeout, 1000), MAX_COMMAND_TIMEOUT_MS);
            if (signal?.aborted) throw abortError();
            return await new Promise((resolve, reject) => {
                let child;
                try {
                    child = runShell(command, { cwd: workdir }, signal);
                } catch (error) {
                    reject(new Error('cannot start the shell: ' + error.message));
                    return;
                }
                const stdout = [];
                const stderr = [];
                let stdoutBytes = 0;
                let stderrBytes = 0;
                const append = (list, chunk, used) => {
                    if (used >= MAX_COMMAND_OUTPUT) return;
                    const room = MAX_COMMAND_OUTPUT - used;
                    list.push(chunk.length <= room ? chunk : chunk.subarray(0, room));
                };
                let timedOut = false;
                let finished = false;
                let killTimer = null;
                const onAbort = () => killTree(child);
                const finish = (code, spawnError) => {
                    if (finished) return;
                    finished = true;
                    clearTimeout(timer);
                    signal?.removeEventListener('abort', onAbort);
                    const out = Buffer.concat(stdout).toString('utf8');
                    const err = Buffer.concat(stderr).toString('utf8');
                    const lines = [
                        'cwd: ' + relativeToCwd(cwd, workdir),
                        'exit_code: ' + (code === null || code === undefined ? 'unknown' : code),
                    ];
                    if (timedOut) lines.push('timed_out: true (killed after ' + timeout + ' ms)');
                    if (spawnError) lines.push('error: ' + spawnError.message);
                    lines.push('stdout:', out.trimEnd() || '(empty)');
                    if (stdoutBytes > MAX_COMMAND_OUTPUT) lines.push('(stdout truncated to ' + MAX_COMMAND_OUTPUT + ' bytes)');
                    lines.push('stderr:', err.trimEnd() || '(empty)');
                    if (stderrBytes > MAX_COMMAND_OUTPUT) lines.push('(stderr truncated to ' + MAX_COMMAND_OUTPUT + ' bytes)');
                    const ok = !timedOut && !spawnError;
                    resolve({ text: lines.join('\n'), isError: !ok });
                };
                const timer = setTimeout(() => {
                    timedOut = true;
                    killTree(child);
                    killTimer = setTimeout(() => finish(null, new Error('the process did not stop after being killed')), 5000);
                    killTimer.unref?.();
                }, timeout);
                child.stdout.on('data', (chunk) => {
                    append(stdout, chunk, stdoutBytes);
                    stdoutBytes += chunk.length;
                });
                child.stderr.on('data', (chunk) => {
                    append(stderr, chunk, stderrBytes);
                    stderrBytes += chunk.length;
                });
                child.once('error', (error) => {
                    clearTimeout(killTimer);
                    finish(null, error);
                });
                child.once('close', (code) => {
                    clearTimeout(killTimer);
                    finish(code);
                });
                if (signal) signal.addEventListener('abort', onAbort, { once: true });
                if (signal?.aborted) onAbort();
            });
        },
    };
}

function killTree(child) {
    if (!child || child.killed) return;
    if (process.platform === 'win32') {
        try {
            spawn('taskkill', ['/pid', String(child.pid), '/T', '/F'], { windowsHide: true });
            return;
        } catch {}
    }
    try { child.kill('SIGKILL'); } catch {}
}

function createBasicTools(session, config = {}) {
    const cwd = path.resolve(session?.cwd || process.cwd());
    return [
        readTool(cwd),
        globTool(cwd),
        grepTool(cwd),
        treeTool(cwd),
        writeTool(cwd),
        runCommandTool(cwd, config),
    ];
}

module.exports = { createBasicTools };
