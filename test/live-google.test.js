const test = require('node:test');
const assert = require('node:assert/strict');
const { loadConfig } = require('../src/config');
const { CdpBrowser } = require('../src/cdp-browser');
const { GoogleAiMode } = require('../src/google-ai-mode');

// A real round trip cannot be hermetic: it needs Chrome, the network, a Google
// profile that is signed in, and tens of seconds. The ordinary suite therefore
// skips it and only a deliberate run asks for it:
//
//   PowerShell:  $env:GOODDY_LIVE_TEST=1; npm run test:live
//   POSIX:       GOODDY_LIVE_TEST=1 npm run test:live
const LIVE = /^(1|true|yes|on)$/i.test(String(process.env.GOODDY_LIVE_TEST || ''));
const REASON = 'live Google check is off: set GOODDY_LIVE_TEST=1 (needs Chrome and a signed-in Google profile)';

function liveSession() {
    return {
        id: 'gooddy_live_' + Date.now().toString(36),
        cwd: process.cwd(),
        mode: 'agent',
        title: 'Live Google check',
        browserId: '',
        tabId: 0,
        turns: [],
        grants: new Set(),
    };
}

test('a real exchange with Google AI Mode answers and keeps one dialogue', { skip: LIVE ? false : REASON, timeout: 300000 }, async (t) => {
    const config = loadConfig();
    const browser = new CdpBrowser(config);
    const ai = new GoogleAiMode(browser, config);
    const session = liveSession();
    t.after(async () => {
        await ai.close(session).catch(() => {});
        await browser.dispose().catch(() => {});
    });

    const first = await ai.prompt(session, 'Reply with exactly one word: OK', () => {});
    assert.ok(first.trim(), 'Google returned an empty answer');
    assert.match(first, /\bOK\b/i, 'the answer does not contain the requested word: ' + first.slice(0, 300));
    const tabId = session.tabId;
    assert.ok(tabId > 0, 'the answer came without an open tab');

    // The same tab must answer the second question: this is the dialogue the
    // provider keeps for one Coddy session, not a fresh page per message.
    const second = await ai.prompt(session, 'Reply with exactly one word: DONE', () => {});
    assert.ok(second.trim(), 'Google returned an empty answer for the second message');
    assert.match(second, /\bDONE\b/i, 'the second answer does not contain the requested word: ' + second.slice(0, 300));
    assert.equal(session.tabId, tabId, 'the second message must continue in the same Google tab');
});
