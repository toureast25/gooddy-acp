const { CdpBrowser } = require('./cdp-browser');
const { GoogleAiMode } = require('./google-ai-mode');
const { findEntry, ledgerPath, readEntries } = require('./message-ledger');

function preview(value, limit = 120) {
    const text = String(value || '').replace(/\s+/g, ' ').trim();
    return text.length > limit ? text.slice(0, limit) + '…' : text;
}

async function recover(config, args = []) {
    const file = ledgerPath(config.home);
    const entries = readEntries(file);
    if (!entries.length) {
        console.log('Message ledger is empty: ' + file);
        return;
    }
    const keyIndex = args.indexOf('--key');
    const key = keyIndex >= 0 ? args[keyIndex + 1] : '';
    let target = key ? findEntry(file, key) : null;
    if (!target && args.includes('--last')) {
        target = [...entries].reverse().find((entry) => entry.status === 'sent' || entry.status === 'sending') || entries[entries.length - 1];
    }
    if (!target) {
        for (const entry of entries.slice(-20)) {
            console.log([
                entry.at,
                entry.status,
                entry.chatId,
                'turn ' + entry.turnIndex,
                preview(entry.text),
                entry.answer ? 'answer: ' + preview(entry.answer) : '',
            ].filter(Boolean).join(' | '));
        }
        return;
    }
    if (target.status === 'answered' && target.answer) {
        console.log(target.answer);
        return;
    }
    const browser = new CdpBrowser(config);
    const ai = new GoogleAiMode(browser, config);
    const session = {
        id: target.sessionId,
        chatId: target.chatId,
        cwd: target.cwd || process.cwd(),
        browserId: '',
        tabId: 0,
        turns: [],
        grants: new Set(),
        savedUrl: target.dialogueUrl,
    };
    try {
        await ai.ensureTab(session);
        console.log(await ai.recoverAnswer(session, target));
    } finally {
        await browser.dispose().catch(() => {});
    }
}

module.exports = { recover };
