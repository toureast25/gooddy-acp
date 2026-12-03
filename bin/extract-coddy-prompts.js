const fs = require('fs');
const path = require('path');
const { execFileSync } = require('child_process');

const ROOT = path.join(__dirname, '..');
const OUT_DIR = path.join(ROOT, 'src', 'coddy-prompts');

const STARTS = {
    agent: "You are Coddy, an AI coding agent with full access to the user's codebase.",
    plan: 'You are Coddy, an AI planning assistant. Your job is to analyze, plan, and document.',
    ask: 'You are Coddy, a repository-grounded technical assistant.',
};

function findCoddy(explicit) {
    if (explicit) return explicit;
    if (process.env.CODDY_EXE) return process.env.CODDY_EXE;
    try {
        const found = execFileSync('where.exe', ['coddy'], { encoding: 'utf8', windowsHide: true })
            .split(/\r?\n/).map((line) => line.trim()).find(Boolean);
        if (found) return found;
    } catch {
        // Fall through to the usual per-user install location.
    }
    const fallback = path.join(process.env.LOCALAPPDATA || '', 'Programs', 'coddy', 'coddy.exe');
    return fs.existsSync(fallback) ? fallback : '';
}

// The Go binary keeps its templates as plain UTF-8 strings. A run of printable
// bytes is one string; splitting it on newlines gives the template lines.
function printableLines(buffer) {
    const runs = [];
    let start = -1;
    for (let i = 0; i < buffer.length; i++) {
        const byte = buffer[i];
        const printable = byte === 9 || byte === 10 || byte === 13 || (byte >= 32 && byte <= 126) || byte >= 128;
        if (printable) {
            if (start < 0) start = i;
        } else if (start >= 0) {
            if (i - start >= 8) runs.push(buffer.subarray(start, i).toString('utf8'));
            start = -1;
        }
    }
    if (start >= 0) runs.push(buffer.subarray(start).toString('utf8'));
    return runs.join('\n').split(/\r?\n/);
}

function extract(lines, mode) {
    const marker = STARTS[mode];
    const index = lines.findIndex((line) => line.includes(marker));
    if (index < 0) throw new Error('template not found: ' + mode);
    const first = lines[index];
    const out = [first.slice(first.indexOf(marker))];
    let memory = false;
    for (let i = index + 1; i < lines.length && out.length < 4000; i++) {
        const line = lines[i];
        out.push(line);
        if (line.trim() === '{{if .Memory}}') memory = true;
        if (memory && line.trim() === '{{end}}' && mode !== 'ask') break;
        if (mode === 'ask' && /^Remain read-only for the entire turn\./.test(line.trim())) break;
    }
    return out.join('\n').trim() + '\n';
}

function main() {
    const executable = findCoddy(process.argv[2]);
    if (!executable || !fs.existsSync(executable)) {
        throw new Error('coddy.exe not found. Pass its path or set CODDY_EXE.');
    }
    const buffer = fs.readFileSync(executable);
    const lines = printableLines(buffer);
    fs.mkdirSync(OUT_DIR, { recursive: true });
    for (const mode of Object.keys(STARTS)) {
        const text = extract(lines, mode);
        const file = path.join(OUT_DIR, mode + '.md');
        fs.writeFileSync(file, text, 'utf8');
        console.log(mode + ': ' + file + ' (' + text.length + ' chars)');
    }
    console.log('source: ' + executable);
}

main();
