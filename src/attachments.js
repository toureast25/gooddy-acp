const fs = require('fs');
const path = require('path');
const { fileURLToPath } = require('url');

const MAX_FILE_BYTES = 32 * 1024 * 1024;
const TEXT_EXTENSIONS = new Set(['.txt', '.md', '.json', '.jsonl', '.yaml', '.yml', '.xml', '.csv', '.tsv', '.js', '.mjs', '.cjs', '.ts', '.tsx', '.jsx', '.py', '.go', '.rs', '.java', '.kt', '.cs', '.cpp', '.c', '.h', '.hpp', '.bsl', '.sql', '.sh', '.ps1', '.bat', '.html', '.css', '.scss', '.toml', '.ini', '.cfg', '.conf', '.log']);

function inside(root, target) {
    const relative = path.relative(root, target);
    return relative && !relative.startsWith('..' + path.sep) && relative !== '..' && !path.isAbsolute(relative);
}

function localPath(uri, cwd) {
    let value = String(uri || '');
    if (/^file:/i.test(value)) value = fileURLToPath(value);
    else if (!/^[A-Za-z]:[\\/]/.test(value) && /^[A-Za-z][A-Za-z0-9+.-]*:/.test(value)) return null;
    const root = fs.realpathSync(cwd);
    const target = path.resolve(root, value);
    if (!inside(root, target)) throw new Error('Attachment path is outside the session workspace: ' + value);
    const real = fs.realpathSync(target);
    if (!inside(root, real)) throw new Error('Attachment resolves outside the session workspace: ' + value);
    const stat = fs.statSync(real);
    if (!stat.isFile()) throw new Error('Attachment is not a regular file: ' + value);
    if (stat.size > MAX_FILE_BYTES) throw new Error('Attachment exceeds the 32 MiB browser transfer limit: ' + value);
    return real;
}

function extensionMime(file) {
    const ext = path.extname(file).toLowerCase();
    if (ext === '.png') return 'image/png';
    if (ext === '.jpg' || ext === '.jpeg') return 'image/jpeg';
    if (ext === '.gif') return 'image/gif';
    if (ext === '.webp') return 'image/webp';
    if (ext === '.pdf') return 'application/pdf';
    if (ext === '.json' || ext === '.jsonl') return 'application/json';
    if (TEXT_EXTENSIONS.has(ext)) return 'text/plain';
    return 'application/octet-stream';
}

function decodeImage(block, index) {
    const data = String(block.data || '');
    if (!data || data.length % 4 === 1 || !/^[A-Za-z0-9+/]*={0,2}$/.test(data)) throw new Error('Image attachment has invalid base64 data');
    const bytes = Buffer.from(data, 'base64');
    if (!bytes.length) throw new Error('Image attachment is empty');
    if (bytes.length > MAX_FILE_BYTES) throw new Error('Image attachment exceeds the 32 MiB browser transfer limit');
    const mimeType = String(block.mimeType || 'application/octet-stream');
    const ext = mimeType === 'image/png' ? '.png' : mimeType === 'image/jpeg' ? '.jpg' : mimeType === 'image/gif' ? '.gif' : mimeType === 'image/webp' ? '.webp' : '';
    return { name: String(block.name || 'image-' + (index + 1) + ext), mimeType, data: bytes };
}

function parsePrompt(prompt, cwd = process.cwd()) {
    if (!Array.isArray(prompt)) return { text: String(prompt || ''), attachments: [] };
    const texts = [];
    const attachments = [];
    for (const block of prompt) {
        if (block?.type === 'text') {
            if (block.text) texts.push(String(block.text));
        } else if (block?.type === 'image') {
            attachments.push(decodeImage(block, attachments.length));
        } else if (block?.type === 'resource') {
            const resource = block.resource || {};
            const name = String(resource.name || (resource.uri ? path.basename(String(resource.uri).split(/[?#]/)[0]) : 'attachment'));
            if (typeof resource.text === 'string') {
                const data = Buffer.from(resource.text, 'utf8');
                if (data.length > MAX_FILE_BYTES) throw new Error('Text attachment exceeds the 32 MiB browser transfer limit');
                attachments.push({ name: path.extname(name) ? name : name + '.txt', mimeType: String(resource.mimeType || 'text/plain'), data });
            } else if (resource.uri) {
                const file = localPath(resource.uri, cwd);
                const mimeType = String(resource.mimeType || extensionMime(file));
                attachments.push({ name: path.basename(file), mimeType, data: fs.readFileSync(file) });
            }
        } else if (block?.type === 'resource_link') {
            const uri = String(block.uri || '');
            if (!uri) continue;
            if (/^file:/i.test(uri) || /^[A-Za-z]:[\\/]/.test(uri) || !/^[A-Za-z][A-Za-z0-9+.-]*:/.test(uri)) {
                const file = localPath(uri, cwd);
                const mimeType = String(block.mimeType || extensionMime(file));
                attachments.push({ name: block.name || path.basename(file), mimeType, data: fs.readFileSync(file) });
            } else {
                texts.push('Link: ' + (block.name || uri) + ' (' + uri + ')');
            }
        }
    }
    return { text: texts.join('\n\n'), attachments };
}

module.exports = { parsePrompt, MAX_FILE_BYTES };
