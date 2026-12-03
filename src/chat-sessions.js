// Coddy starts a fresh ACP session when its agent process is gone (an app
// restart, for example), so the ACP session id cannot identify a chat across
// restarts. The chat id (sess_...) can: its bundle keeps the working directory
// and the user's messages. The provider finds the chat of the prompt it just
// received and keeps that chat's Google dialogue binding, so an old chat
// continues its old AI Mode conversation instead of opening a new one.

const fs = require('fs');
const os = require('os');
const path = require('path');
const { normalizeDialogueUrl } = require('./sessions');

function chatsPath(home) {
    return path.join(home || os.homedir(), 'gooddy-chats.json');
}

function readChats(home) {
    try {
        const data = JSON.parse(fs.readFileSync(chatsPath(home), 'utf8'));
        if (data?.version === 1 && data.chats && typeof data.chats === 'object') {
            return { version: 1, chats: Object.assign(Object.create(null), data.chats) };
        }
    } catch {}
    return { version: 1, chats: Object.create(null) };
}

function writeChats(home, store) {
    fs.mkdirSync(path.dirname(chatsPath(home)), { recursive: true });
    fs.writeFileSync(chatsPath(home), JSON.stringify(store, null, 2));
}

function loadChatDialogue(home, chatId) {
    const entry = readChats(home).chats[String(chatId || '')];
    if (!entry?.url) return null;
    const url = normalizeDialogueUrl(entry.url);
    if (!url) return null;
    return { url, title: String(entry.title || '') };
}

function saveChatDialogue(home, chatId, url, title) {
    const value = normalizeDialogueUrl(url);
    if (!chatId || !value) return false;
    const store = readChats(home);
    store.chats[String(chatId)] = {
        url: value,
        title: String(title || '').slice(0, 200),
        updatedAt: new Date().toISOString(),
    };
    writeChats(home, store);
    return true;
}

function normalizeText(value) {
    return String(value || '').replace(/\s+/g, ' ').trim();
}

function sameDirectory(left, right) {
    try {
        return path.resolve(String(left || '')).toLowerCase() === path.resolve(String(right || '')).toLowerCase();
    } catch {
        return false;
    }
}

function findChatId(home, cwd, text) {
    const wanted = normalizeText(text);
    const root = path.join(home || os.homedir(), 'sessions');
    let entries;
    try {
        entries = fs.readdirSync(root);
    } catch {
        return '';
    }
    const rows = [];
    for (const dir of entries) {
        if (!/^sess_[A-Za-z0-9]+$/.test(dir)) continue;
        try {
            const info = JSON.parse(fs.readFileSync(path.join(root, dir, 'session.json'), 'utf8'));
            if (!sameDirectory(info.cwd, cwd)) continue;
            rows.push({ id: dir, updatedAt: String(info.updatedAt || '') });
        } catch {}
    }
    rows.sort((left, right) => right.updatedAt.localeCompare(left.updatedAt));
    // The prompt was just typed in this chat, so the chat is the most recently
    // updated one in this workspace. The last user message confirms it when the
    // bundle can be read; the timestamp alone still identifies it when Coddy
    // stored the message in another shape.
    for (const row of rows.slice(0, 8)) {
        if (!wanted) break;
        try {
            const data = JSON.parse(fs.readFileSync(path.join(root, row.id, 'messages.json'), 'utf8'));
            const messages = Array.isArray(data) ? data : (data.messages || []);
            for (let index = messages.length - 1; index >= 0; index--) {
                const message = messages[index];
                if (message?.role !== 'user') continue;
                const content = normalizeText(typeof message.content === 'string' ? message.content : '');
                if (content === wanted || (content.length > wanted.length && content.includes(wanted))) return row.id;
                break;
            }
        } catch {}
    }
    const newest = rows[0];
    if (newest) {
        const updated = Date.parse(newest.updatedAt);
        const age = Date.now() - updated;
        if (Number.isFinite(updated) && age >= 0 && age < 120000) return newest.id;
    }
    return '';
}

module.exports = { findChatId, loadChatDialogue, saveChatDialogue, chatsPath };
