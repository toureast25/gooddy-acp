const fs = require('fs');
const path = require('path');
const { CdpBrowser } = require('./cdp-browser');
const { GoogleAiMode } = require('./google-ai-mode');

const DEFAULT_QUESTION = 'Reply with exactly one word: OK';
const DEFAULT_FIXTURE = path.join(__dirname, '..', 'test', 'fixtures', 'google-aimode.html');

/**
 * `gooddy-acp inspect` asks Google AI Mode a question and prints how the answer
 * is really marked up: the containers, headings and attributes the extraction
 * strategies look for. It is the tool for a Google layout change — the report
 * says which selector belongs into the selectors config instead of a guess.
 *
 * With `--save [file]` the answer block is written as an HTML fixture, which
 * `test/google-fixture.test.js` then checks the configured selectors against.
 */
async function inspect(config, args = []) {
    const saveIndex = args.indexOf('--save');
    const save = saveIndex >= 0;
    const requested = save ? args[saveIndex + 1] : '';
    const fixtureFile = requested && !requested.startsWith('--') ? path.resolve(requested) : DEFAULT_FIXTURE;
    const question = args
        .filter((arg, index) => !arg.startsWith('--') && (!save || index !== saveIndex + 1))
        .join(' ').trim() || DEFAULT_QUESTION;

    const browser = new CdpBrowser(config);
    const ai = new GoogleAiMode(browser, config);
    const session = {
        id: 'gooddy_inspect_' + Date.now().toString(36),
        cwd: process.cwd(),
        mode: 'agent',
        title: 'Inspect',
        browserId: '',
        tabId: 0,
        turns: [],
        grants: new Set(),
    };
    try {
        const answer = await ai.prompt(session, question);
        const snapshot = await ai.snapshot(session);
        const dom = await browser.call(session.browserId, 'answer_dom', ai.caller(session), {}, session.tabId);
        console.log(JSON.stringify({
            question,
            answer: String(answer || '').slice(0, 400),
            strategyUsed: snapshot?.meta?.strategyUsed || '',
            url: snapshot?.url || '',
            dom,
        }, null, 2));
        if (save) {
            if (!dom?.answerHtml) throw new Error('Chrome returned no answer markup to save; the page has no [data-subtree="aimc"] block');
            const header = '<!-- Real Google AI Mode markup, captured ' + new Date().toISOString()
                + ' from ' + String(dom.url || '').replace(/-->/g, '')
                + '\n     Regenerate with: node bin\\gooddy-acp.js inspect --save -->\n';
            fs.mkdirSync(path.dirname(fixtureFile), { recursive: true });
            fs.writeFileSync(fixtureFile, header + dom.answerHtml + '\n');
            console.log('Fixture: ' + fixtureFile + ' (' + Buffer.byteLength(dom.answerHtml) + ' bytes)');
        }
    } finally {
        await ai.close(session).catch(() => {});
        await browser.dispose().catch(() => {});
    }
}

module.exports = { inspect, DEFAULT_QUESTION, DEFAULT_FIXTURE };
