const fs = require('fs');
const os = require('os');
const path = require('path');

function storePath(home) {
    return path.join(home || os.tmpdir(), 'gooddy-sessions.json');
}

function normalizeDialogueUrl(value) {
    try {
        const url = new URL(value);
        if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password) return '';
        if (!/(^|\.)google\.com$/i.test(url.hostname)) return '';
        if (url.pathname !== '/aimode' && url.searchParams.get('udm') !== '50') return '';
        url.hash = '';
        return url.toString();
    } catch {
        return '';
    }
}

function emptyStore() {
    return { version: 1, sessions: Object.create(null) };
}

function readStore(file) {
    let data;
    try {
        data = JSON.parse(fs.readFileSync(file, 'utf8'));
    } catch {
        return emptyStore();
    }
    if (data?.version === 1 && data.sessions && typeof data.sessions === 'object') {
        return { version: 1, sessions: Object.assign(Object.create(null), data.sessions) };
    }
    const store = emptyStore();
    for (const [sessionId, value] of Object.entries(data || {})) {
        if (typeof value !== 'string') continue;
        const url = normalizeDialogueUrl(value);
        if (url) store.sessions[sessionId] = { url, title: '', updatedAt: '' };
    }
    return store;
}

function writeStore(file, store) {
    fs.mkdirSync(path.dirname(file), { recursive: true });
    const temporary = file + '.tmp-' + process.pid + '-' + Date.now();
    try {
        fs.writeFileSync(temporary, JSON.stringify(store, null, 2), { mode: 0o600 });
        fs.renameSync(temporary, file);
    } finally {
        try { fs.rmSync(temporary, { force: true }); } catch (error) {
            console.warn('[gooddy-acp] Failed to remove temporary session store', { file: temporary, error: error?.message || String(error) });
        }
    }
}

function loadDialogue(home, sessionId) {
    const id = String(sessionId || '');
    if (!id) return null;
    const store = readStore(storePath(home));
    return store.sessions[id] || null;
}

function saveDialogue(home, sessionId, value, title = '', options = {}) {
    const id = String(sessionId || '');
    const url = normalizeDialogueUrl(value);
    if (!id || !url) return { ok: false, reason: 'invalid' };
    const file = storePath(home);
    const store = readStore(file);
    for (const [otherId, entry] of Object.entries(store.sessions)) {
        if (otherId !== id && normalizeDialogueUrl(entry?.url) === url) {
            if (!options?.force) return { ok: false, reason: 'conflict', sessionId: otherId };
            delete store.sessions[otherId];
        }
    }
    store.sessions[id] = { url, title: String(title || '').slice(0, 200), updatedAt: new Date().toISOString() };
    writeStore(file, store);
    return { ok: true };
}


function listDialogues(home) {
    const store = readStore(storePath(home));
    return Object.entries(store.sessions)
        .map(([sessionId, entry]) => ({ sessionId, ...entry }))
        .sort((left, right) => String(right.updatedAt || '').localeCompare(String(left.updatedAt || '')));
}

module.exports = {
    storePath,
    normalizeDialogueUrl,
    loadDialogue,
    saveDialogue,
    listDialogues,
};
