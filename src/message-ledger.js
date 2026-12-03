const crypto = require('crypto');
const fs = require('fs');
const os = require('os');
const path = require('path');

function ledgerPath(home) {
    return path.join(home || path.join(os.homedir(), '.coddy'), 'gooddy', 'message-ledger.jsonl');
}

function sha256(value) {
    return crypto.createHash('sha256').update(String(value == null ? '' : value)).digest('hex');
}

function attachmentHash(attachments) {
    return (Array.isArray(attachments) ? attachments : [])
        .map((item) => String(item?.name || '') + ':' + sha256(item?.data ? Buffer.from(item.data).toString('base64') : ''))
        .join('|');
}

// A retry of the same turn produces the same key; a new user message or a new
// tool round produces a different one, so recovery never suppresses new work.
function messageKey({ chatId, sessionId, turnIndex, round, text, attachments }) {
    return sha256([
        String(chatId || sessionId || ''),
        Number.isFinite(turnIndex) ? turnIndex : 0,
        Number.isFinite(round) ? round : 0,
        String(text == null ? '' : text),
        attachmentHash(attachments),
    ].join('\0'));
}

function readEntries(file) {
    try {
        return fs.readFileSync(file, 'utf8').split(/\r?\n/).filter(Boolean).map((line) => {
            try {
                return JSON.parse(line);
            } catch {
                return null;
            }
        }).filter(Boolean);
    } catch {
        return [];
    }
}

function findEntry(file, key) {
    const entries = readEntries(file);
    for (let index = entries.length - 1; index >= 0; index--) {
        if (entries[index].key === key) return entries[index];
    }
    return null;
}

function appendEntry(file, entry) {
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.appendFileSync(file, JSON.stringify(entry) + '\n');
    return entry;
}

function updateEntry(file, entry) {
    return appendEntry(file, { ...entry, at: new Date().toISOString() });
}

module.exports = { appendEntry, attachmentHash, findEntry, ledgerPath, messageKey, readEntries, sha256, updateEntry };
