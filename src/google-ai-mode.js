const fs = require('fs');
const os = require('os');
const path = require('path');
const { MAX_FILE_BYTES } = require('./attachments');
const { fillFileDialog: fillNativeFileDialog } = require('./native-file-dialog');
const { normalizeDialogueUrl, loadDialogue, saveDialogue, listDialogues } = require('./sessions');
const { appendEntry, findEntry, ledgerPath, messageKey, sha256, updateEntry } = require('./message-ledger');
const { createSelectors } = require('./google-selectors');

const dialogueOwners = new Map();

const defaultSelectors = createSelectors();
const DEFAULT_HEADING = new RegExp(defaultSelectors.patterns.responseHeading.source, defaultSelectors.patterns.responseHeading.flags);
const FOOTER = new RegExp(defaultSelectors.patterns.footer.source, defaultSelectors.patterns.footer.flags);
const FINAL = new RegExp(defaultSelectors.patterns.final.source, defaultSelectors.patterns.final.flags);
const BLOCKED = new RegExp(defaultSelectors.patterns.blocked.source, defaultSelectors.patterns.blocked.flags);

const degradedExtractionSessions = new Set();

function resetDegradedExtractionWarnings() {
    degradedExtractionSessions.clear();
}

function extractionStrategyOf(snapshot) {
    return String(snapshot?.meta?.strategyUsed || snapshot?.strategyUsed || '').trim();
}

function isBlankUrl(url) {
    const value = String(url || '').trim();
    return !value || /^about:blank$/i.test(value);
}

function hasAnswerHeading(snapshot) {
    const text = String(snapshot?.text || '');
    if (!text) return false;
    return text.split('\n').some((line) => DEFAULT_HEADING.test(line.trim()));
}

function warnDegradedExtraction(session, snapshot, logger = console) {
    const strategy = extractionStrategyOf(snapshot);
    if (!strategy || strategy === 'primary') return false;
    // A tab that has not navigated yet is a load race, not a degraded page: the
    // next snapshot on the real page reports the strategy that matters.
    if (isBlankUrl(snapshot?.url)) return false;
    // Before the answer is rendered there is nothing to parse structurally, so
    // a text-fallback snapshot without a response heading is the normal state
    // of a page that is still thinking, not a broken extraction.
    if (!hasAnswerHeading(snapshot)) return false;
    const key = session && session.id != null ? String(session.id) : String(session);
    if (degradedExtractionSessions.has(key)) return false;
    degradedExtractionSessions.add(key);
    const message = '[gooddy-acp] Google AI Mode extraction degraded to ' + strategy + ' for session ' + key;
    if (logger && typeof logger.warn === 'function') {
        logger.warn(message, { sessionId: key, strategyUsed: strategy, url: snapshot?.url });
    } else if (typeof logger === 'function') {
        logger(message);
    }
    return true;
}

function countVisibleButtons(snapshot) {
    const elements = Array.isArray(snapshot?.elements) ? snapshot.elements : [];
    return elements.filter((element) => {
        if (element.disabled) return false;
        const width = element.width === undefined ? 1 : Number(element.width || 0);
        const height = element.height === undefined ? 1 : Number(element.height || 0);
        if (width === 0 && height === 0 && element.width !== undefined && element.height !== undefined) return false;
        const role = String(element.role || '').toLowerCase();
        const tag = String(element.tag || '').toLowerCase();
        return role === 'button' || tag === 'button';
    }).length;
}

function countVisibleInputs(snapshot) {
    const elements = Array.isArray(snapshot?.elements) ? snapshot.elements : [];
    return elements.filter((element) => {
        if (element.disabled) return false;
        const width = element.width === undefined ? 1 : Number(element.width || 0);
        const height = element.height === undefined ? 1 : Number(element.height || 0);
        if (width === 0 && height === 0 && element.width !== undefined && element.height !== undefined) return false;
        const role = String(element.role || '').toLowerCase();
        const tag = String(element.tag || '').toLowerCase();
        const type = String(element.type || '').toLowerCase();
        if (tag === 'input' && type && !['text', 'search', 'url', 'email', 'tel', 'file', ''].includes(type)) return false;
        return role === 'textbox' || role === 'searchbox' || tag === 'textarea' || tag === 'input';
    }).length;
}

function snapshotDiagnostics(snapshot) {
    const url = snapshot?.url || '';
    const strategyUsed = extractionStrategyOf(snapshot) || 'unknown';
    return 'Snapshot diagnostics: URL=' + url + ', strategyUsed=' + strategyUsed + ', visibleButtons=' + countVisibleButtons(snapshot) + ', visibleInputs=' + countVisibleInputs(snapshot) + '.';
}

function sleep(ms, signal) {
    return new Promise((resolve, reject) => {
        const timer = setTimeout(resolve, ms);
        signal?.addEventListener('abort', () => {
            clearTimeout(timer);
            reject(abortError());
        }, { once: true });
    });
}

function abortError() {
    const error = new Error('Operation cancelled');
    error.name = 'AbortError';
    return error;
}

function headingPattern(custom) {
    if (!custom) return DEFAULT_HEADING;
    try {
        return new RegExp(custom, 'i');
    } catch {
        throw new Error('GOODDY_RESPONSE_HEADING is not a valid regular expression');
    }
}

function headingLine(line) {
    return String(line || '').trim().replace(/^#{1,6}\s+/, '');
}

function extractLatestResponse(text, custom = '') {
    const lines = String(text || '').replace(/\r/g, '').split('\n');
    const heading = headingPattern(custom);
    let start = -1;
    for (let index = 0; index < lines.length; index++) {
        if (heading.test(headingLine(lines[index]))) start = index;
    }
    if (start < 0) return '';
    // Use the LAST footer: a file card ("Ваш файл") or "Попробовать без
    // персонализации" can appear in the middle of the answer, before the
    // closing question. Cutting at the first one dropped that question.
    let end = lines.length;
    let footer = -1;
    for (let index = start + 1; index < lines.length; index++) {
        if (FOOTER.test(headingLine(lines[index]))) footer = index;
    }
    if (footer >= 0) end = footer;
    // Keep content after a mid-answer card but drop every footer line itself:
    // the last footer is the end, earlier ones are UI chrome inside the answer.
    const kept = [];
    for (let index = start + 1; index < end; index++) {
        if (FOOTER.test(headingLine(lines[index]))) continue;
        kept.push(lines[index]);
    }
    let result = kept.join('\n').trim();
    if (result.includes('You are running inside gooddy-acp.') || result.includes('Available tools:') || result.startsWith('[{"tool":')) {
        return '';
    }
    return result;
}

function countAnswerHeadings(text, custom = '') {
    const heading = headingPattern(custom);
    return String(text || '').replace(/\r/g, '').split('\n')
        .filter((line) => heading.test(headingLine(line))).length;
}

const { cleanAnswerText } = require('./answer-filter');

function latestAnswer(snapshot, custom = '', format = 'markdown') {
    // aiMarkdown is the answer block serialized inside the page (headings,
    // lists, tables, bold, links). aiResponse comes from the inline
    // [data-subtree="aimfl"] spans and keeps only the first fragment of a
    // multi-paragraph answer, so it is the last resort. The page text is the
    // plain-text fallback when Google's layout has no serializable answer.
    if (format !== 'text') {
        const markdown = typeof snapshot?.aiMarkdown === 'string' ? snapshot.aiMarkdown.trim() : '';
        const headings = countAnswerHeadings(markdown, custom);
        // The serialized root is the latest answer. Some layouts render the
        // "Ответ в режиме ИИ" heading outside that root, so an absent heading is
        // normal; several headings mean the root spans a whole conversation and
        // the page text decides which answer is the latest one.
        if (markdown && headings <= 1) {
            const body = extractLatestResponse(markdown, custom);
            if (body) return cleanAnswerText(body);
            // A heading that Google wrote before the body is not an answer: the
            // body arrives a moment later, and a heading already sent to Coddy
            // could never be replaced by it.
            if (headings === 0) return cleanAnswerText(markdown);
        }
    }
    const fromText = extractLatestResponse(snapshot?.text, custom);
    if (fromText) return cleanAnswerText(fromText);
    return cleanAnswerText(snapshot?.aiResponse || '');
}

function answerImagesOf(snapshot, limit = 4) {
    const list = Array.isArray(snapshot?.aiImages) ? snapshot.aiImages : [];
    const out = [];
    const seen = new Set();
    for (const image of list) {
        if (out.length >= limit) break;
        const data = String(image?.data || '');
        const mimeType = String(image?.mimeType || '').toLowerCase();
        if (!data || !/^image\/(png|jpeg|gif|webp)$/.test(mimeType) || seen.has(data)) continue;
        if (!/^[A-Za-z0-9+/]+={0,2}$/.test(data)) continue;
        seen.add(data);
        out.push({
            mimeType,
            data,
            alt: String(image.alt || ''),
            width: Number(image.width) || 0,
            height: Number(image.height) || 0,
        });
    }
    return out;
}

// While Google is still writing, only whole blocks are emitted: an inline run
// can change from "word" to "**word**" when it closes, which would break the
// growing-prefix contract of the streaming loop. The trailing unfinished block
// is held back and emitted as soon as the answer is complete.
function stableMarkdownPrefix(markdown) {
    const lines = String(markdown || '').split('\n');
    let fence = false;
    let offset = 0;
    let cut = 0;
    for (let index = 0; index < lines.length; index++) {
        const line = lines[index];
        if (/^\s*```/.test(line)) fence = !fence;
        offset += line.length + 1;
        if (!fence && !line.trim() && index + 1 < lines.length) cut = offset;
    }
    return cut > 0 ? markdown.slice(0, cut) : '';
}

function elementArea(element) {
    const width = Number(element?.width);
    const height = Number(element?.height);
    if (Number.isFinite(width) && Number.isFinite(height)) return Math.max(0, width) * Math.max(0, height);
    return 1;
}

function findInput(snapshot) {
    const elements = Array.isArray(snapshot?.elements) ? snapshot.elements : [];
    const candidates = elements.filter((element) => {
        const role = String(element.role || '').toLowerCase();
        const tag = String(element.tag || '').toLowerCase();
        const type = String(element.type || '').toLowerCase();
        if (element.disabled) return false;
        if (tag === 'input' && type && !['text', 'search', 'url', 'email', 'tel'].includes(type)) return false;
        return role === 'textbox' || role === 'searchbox' || tag === 'textarea' || tag === 'input';
    });
    const named = candidates.filter((element) => /задайте вопрос|о чем вы хотите спросить|спросите|ask (?:ai|a question|anything)|what do you want to ask|поиск|search/i.test(String(element.name || '')));
    const pool = named.length ? named : candidates;
    return pool.slice().sort((left, right) => elementArea(right) - elementArea(left))[0] || null;
}

function findSendButton(snapshot) {
    const elements = Array.isArray(snapshot?.elements) ? snapshot.elements : [];
    return elements.filter((element) => {
        const name = String(element.name || '').trim();
        const role = String(element.role || '').toLowerCase();
        const tag = String(element.tag || '').toLowerCase();
        return !element.disabled
            && (role === 'button' || tag === 'button')
            && /^(?:отправить|send|submit)$/i.test(name);
    }).sort((left, right) => elementArea(right) - elementArea(left))[0] || null;
}

function findFileInput(snapshot) {
    const elements = Array.isArray(snapshot?.elements) ? snapshot.elements : [];
    return elements.find((element) => String(element.tag || '').toLowerCase() === 'input' && String(element.type || '').toLowerCase() === 'file') || null;
}

function findAddFilesButton(snapshot) {
    const elements = Array.isArray(snapshot?.elements) ? snapshot.elements : [];
    return elements.find((element) => {
        const name = String(element.name || '').trim();
        const role = String(element.role || '').toLowerCase();
        const tag = String(element.tag || '').toLowerCase();
        return (role === 'button' || role === 'menuitem' || tag === 'button')
            && /^(?:добавьте файлы|добавить файлы|добавить изображения|add files|add images|add files, tools)/i.test(name);
    }) || null;
}

function findSignInButton(snapshot) {
    const elements = Array.isArray(snapshot?.elements) ? snapshot.elements : [];
    return elements.find((element) => {
        const role = String(element.role || '').toLowerCase();
        const tag = String(element.tag || '').toLowerCase();
        const name = String(element.name || '').trim();
        return !element.disabled && (role === 'button' || role === 'link' || tag === 'button' || tag === 'a')
            && /^(?:войти|sign in)$/i.test(name);
    }) || null;
}

function requiresSignIn(snapshot) {
    if (findSignInButton(snapshot)) return true;
    return /^(?:Вы не вошли в аккаунт\.?|You(?:'re| are) not signed in\.?|Sign in to continue\.?)$/im.test(String(snapshot?.text || ''));
}

function signInError() {
    return new Error('Google is not signed in in the browser gooddy-acp uses. Sign in there, or start Coddy with bin/coddy-chrome-cdp.cmd so the agent shares the Coddy window profile; gooddy-acp will not copy cookies.');
}

function safeAttachmentName(value) {
    const name = path.basename(String(value || 'attachment').replace(/\\/g, '/'))
        .replace(/[\u0000-\u001f<>:"|?*]/g, '_')
        .replace(/[. ]+$/, '')
        .slice(0, 180);
    return name || 'attachment';
}

function attachmentVisible(snapshot, name) {
    const expected = name.toLocaleLowerCase();
    const values = [snapshot?.text, ...(Array.isArray(snapshot?.elements) ? snapshot.elements.map((element) => element.name) : [])];
    return values.some((value) => String(value || '').toLocaleLowerCase().includes(expected));
}

// A last resort when the page exposes no attachment channel at all: put the
// small text attachments (the tool manifest, tool results) into the prompt
// itself. It keeps tools working in an unfamiliar AI Mode layout; binary
// attachments and oversized payloads are left for the manual path.
function inlineAttachments(attachments, budget = 7000) {
    const parts = [];
    let total = 0;
    for (const attachment of attachments || []) {
        const name = safeAttachmentName(attachment.name || 'attachment');
        if (!/\.(?:json|md|txt)$/i.test(name)) continue;
        const data = Buffer.isBuffer(attachment.data) ? attachment.data : Buffer.from(attachment.data || '');
        if (!data.length || data.length > 200000) continue;
        const block = '\n[gooddy attachment ' + name + ']\n' + data.toString('utf8') + '\n[/gooddy attachment]\n';
        if (total + block.length > budget) continue;
        parts.push(block);
        total += block.length;
    }
    return parts.join('');
}

function isGenerating(snapshot) {
    const elements = Array.isArray(snapshot?.elements) ? snapshot.elements : [];
    // Google keeps a hidden "Остановить" button in the DOM while it is idle.
    // Treating it as an active generation made every submission look accepted,
    // so the provider waited out its full timeout instead of retrying the send.
    return elements.some((element) => (Number(element.width) > 0 || Number(element.height) > 0)
        && /остановить|stop generating|stop response|прекратить/i.test(String(element.name || '')));
}

function submissionAccepted(snapshot, previous, baseline, text, custom = '') {
    if (!snapshot) return false;
    if (previous?.url && snapshot.url && snapshot.url !== previous.url) return true;
    if (isGenerating(snapshot)) return true;
    const answer = latestAnswer(snapshot, custom);
    if (answer && answer !== baseline) return true;
    const input = findInput(snapshot);
    return Boolean(input && typeof input.value === 'string' && text && input.value !== text);
}

function safeSessionId(value) {
    const safe = String(value || '').replace(/[^A-Za-z0-9._-]/g, '_').slice(0, 128);
    return safe || 'session';
}

function isAiModeUrl(value) {
    try {
        const url = new URL(value);
        return /(^|\.)google\.com$/i.test(url.hostname)
            && (url.pathname === '/aimode' || url.searchParams.get('udm') === '50');
    } catch {
        return false;
    }
}

function commonPrefixLength(left, right) {
    const length = Math.min(left.length, right.length);
    let index = 0;
    while (index < length && left[index] === right[index]) index++;
    return index;
}

function claimDialogue(sessionId, value) {
    const url = normalizeDialogueUrl(value);
    if (!url) return '';
    const owner = dialogueOwners.get(url);
    if (owner && owner !== sessionId) {
        throw new Error('This Google dialogue is already bound to another Coddy session; gooddy-acp will not mix their contexts.');
    }
    dialogueOwners.set(url, sessionId);
    return url;
}

function releaseDialogue(sessionId, value) {
    const url = normalizeDialogueUrl(value);
    if (url && dialogueOwners.get(url) === sessionId) dialogueOwners.delete(url);
}

function saveCurrentDialogue(home, session, value) {
    const url = claimDialogue(session.id, value);
    if (!url) throw new Error('Google AI Mode did not return a dialogue URL; the session binding was not changed.');
    const saved = saveDialogue(home, session.id, url, session.title);
    if (!saved.ok) {
        releaseDialogue(session.id, url);
        if (saved.reason === 'conflict') {
            throw new Error('This Google dialogue is already bound to Coddy session ' + saved.sessionId + '; gooddy-acp will not mix their contexts.');
        }
        throw new Error('The Google dialogue binding could not be saved.');
    }
    session.savedUrl = url;
    session.dialogueUrl = url;
}

class GoogleAiMode {
    constructor(browser, config, dependencies = {}) {
        this.browser = browser;
        this.config = config;
        this.selectors = createSelectors(config);
        this.fillFileDialog = dependencies.fillFileDialog || fillNativeFileDialog;
        this.platform = dependencies.platform || process.platform;
    }

    caller(session) {
        return { sessionId: safeSessionId(session.id), title: session.title || 'Google AI Mode' };
    }

    async connectedBrowser(session, signal) {
        const caller = this.caller(session);
        const browsers = await this.browser.list(caller, signal);
        if (!browsers.length) throw new Error('Chrome is not reachable over the DevTools port. Start Chrome or let gooddy-acp launch it.');
        const browser = browsers[0];
        session.browserId = browser.id;
        return browser;
    }

    async openNewTab(session, signal, targetUrl = '') {
        const browser = await this.connectedBrowser(session, signal);
        const url = targetUrl || this.config.googleUrl;
        const opened = await this.browser.call(browser.id, 'open_tab', this.caller(session), { url }, undefined, signal);
        if (!Number.isInteger(opened.tabId)) throw new Error('Chrome opened a browser tab but returned no tab id.');
        session.tabId = opened.tabId;
        await this.waitForTabNavigation(session, signal);
        return opened.tabId;
    }

    // open_tab answers as soon as the target exists, so the first snapshot can
    // still be about:blank: a blank DOM only ever yields the text fallback.
    // Waiting for the navigation keeps the first read on the real page.
    async waitForTabNavigation(session, signal) {
        const timeout = Number(this.config.tabLoadTimeoutMs) || 20000;
        const deadline = Date.now() + timeout;
        let url = '';
        while (Date.now() < deadline) {
            let listed;
            try {
                listed = await this.browser.call(session.browserId, 'list_tabs', this.caller(session), {}, undefined, signal);
            } catch (error) {
                if (signal?.aborted || error?.name === 'AbortError') throw error;
                // A browser that cannot list tabs cannot be asked to wait; the
                // snapshot that follows still shows the page.
                return '';
            }
            const tab = (Array.isArray(listed?.tabs) ? listed.tabs : []).find((item) => item.id === session.tabId);
            url = String(tab?.url || '');
            // Any real page counts: a sign-in or consent page is handled later
            // by waitForInput, which knows how to walk the person through it.
            if (!isBlankUrl(url)) return url;
            await sleep(Math.min(Number(this.config.pollIntervalMs) || 500, 200), signal);
        }
        throw new Error('Chrome opened a tab but it stayed on ' + (url || 'about:blank')
            + ' for ' + Math.round(timeout / 1000) + ' s; Google AI Mode did not load. Check the network and the Google sign-in.');
    }

    // A tab can be closed by the user between two turns. Its id stays in the
    // session, and every CDP call then fails with "Session with given id not
    // found" instead of continuing the dialogue. The saved dialogue URL is the
    // source of truth, so a dead tab is reopened from it.
    async tabIsOpen(session, signal) {
        if (!session.tabId) return false;
        try {
            const result = await this.browser.call(session.browserId, 'ping', this.caller(session), {}, session.tabId, signal);
            return result?.ok === true;
        } catch (error) {
            if (signal?.aborted || error?.name === 'AbortError') throw error;
            return false;
        }
    }

    // Google's session can expire between turns. Instead of failing the turn,
    // open a visible sign-in window in the same Chrome profile (the cookies stay
    // there) and wait for the person to sign in.
    async waitForSignIn(session, signal) {
        const target = session.savedUrl || this.config.googleUrl;
        const url = 'https://accounts.google.com/ServiceLogin?continue=' + encodeURIComponent(target);
        const browser = await this.connectedBrowser(session, signal);
        const opened = await this.browser.call(browser.id, 'open_tab', this.caller(session), { url, foreground: true }, undefined, signal);
        if (Number.isInteger(opened?.tabId)) session.tabId = opened.tabId;
        const timeout = Number(this.config.signInTimeoutMs) || 300000;
        const deadline = Date.now() + timeout;
        while (Date.now() < deadline) {
            await sleep(Number(this.config.pollIntervalMs) || 2000, signal);
            const snapshot = await this.snapshot(session, signal);
            if (/accounts\.google\.com/i.test(String(snapshot.url || ''))) continue;
            if (!requiresSignIn(snapshot) && findInput(snapshot)) return;
        }
        throw new Error('Google sign-in did not finish within ' + Math.round(timeout / 1000) + ' s. Sign in in the window gooddy-acp opened, then send the message again.');
    }

    async ensureTab(session, signal) {
        if (session.tabId && await this.tabIsOpen(session, signal)) return session.tabId;
        if (session.tabId) {
            session.tabId = 0;
            session.restoredDialogue = false;
        }
        const saved = session.savedUrl ? { url: session.savedUrl, title: session.title } : loadDialogue(this.config.home, session.id);
        if (saved?.url) {
            const bound = saveDialogue(this.config.home, session.id, saved.url, session.title, { force: Boolean(session.savedUrl) });



            if (!bound.ok) {
                const conflict = bound.reason === 'conflict'
                    ? 'This Google dialogue is already bound to Coddy session ' + bound.sessionId + '; '
                    : '';
                throw new Error(conflict + 'gooddy-acp will not mix their contexts.');
            }
            const savedUrl = claimDialogue(session.id, saved.url);
            const browser = await this.connectedBrowser(session, signal);
            const tabs = Array.isArray(browser.tabs) ? browser.tabs : [];
            const existing = tabs.find((tab) => normalizeDialogueUrl(tab.url) === savedUrl);
            if (existing && await this.tabIsOpen({ ...session, tabId: existing.id }, signal)) {
                session.tabId = existing.id;
            } else {
                session.tabId = await this.openNewTab(session, signal, savedUrl);
            }
            session.savedUrl = savedUrl;
            session.dialogueUrl = savedUrl;
            session.restoredDialogue = true;
            return session.tabId;
        }
        session.restoredDialogue = false;
        session.tabId = await this.openNewTab(session, signal);
        return session.tabId;
    }

    loadDialogue(sessionId) {
        return loadDialogue(this.config.home, sessionId);
    }

    listSessions() {
        return listDialogues(this.config.home);
    }

    async snapshot(session, signal) {
        const result = await this.browser.call(session.browserId, 'snapshot', this.caller(session), {}, session.tabId, signal);
        warnDegradedExtraction(session, result);
        return result;
    }

    async waitForInput(session, signal) {
        const deadline = Date.now() + 30000;
        while (Date.now() < deadline) {
            const snapshot = await this.snapshot(session, signal);
            if (requiresSignIn(snapshot)) {
                // The first snapshot can be a blank loading page, so the sign-in
                // check in prompt() may miss an expired session. Handle it here
                // as well instead of failing the turn.
                await this.waitForSignIn(session, signal);
                continue;
            }
            if (BLOCKED.test(snapshot.text || '')) {
                session.keepTabOpen = true;
                throw new Error('Google asked for a CAPTCHA or unusual-traffic check. Solve it manually in the shared browser tab; gooddy-acp will not bypass it.');
            }

            if (/Обзор от ИИ|AI Overview/i.test(snapshot.text || '') && !/Чат в режиме ИИ|AI Mode chat|AI Mode conversation/i.test(snapshot.text || '')) {
                throw new Error('Google opened a regular search AI Overview instead of an AI Mode chat. Sign in to Google and open ' + this.config.googleUrl + ' manually; no message was sent.');
            }
            const input = findInput(snapshot);
            if (input?.ref) return input.ref;
            await sleep(150, signal);
        }
        throw new Error('Google AI Mode input was not found. Open ' + this.config.googleUrl + ' in the shared tab and check the page manually.');
    }

    async waitForAttachment(session, name, signal) {
        const deadline = Date.now() + Math.min(60000, this.config.timeoutMs || 60000);
        while (Date.now() < deadline) {
            if (this.browser.canProbeText) {
                const probe = await this.browser.call(
                    session.browserId, 'has_text', this.caller(session), { text: name }, session.tabId, signal,
                ).catch(() => null);
                if (probe?.found) return;
            } else {
                const snapshot = await this.snapshot(session, signal);
                if (attachmentVisible(snapshot, name)) return;
            }
            // The chip appears within a few hundred milliseconds; a full
            // second here adds dead time to every attached file.
            await sleep(Math.min(Number(this.config.pollIntervalMs) || 500, 100), signal);
        }
        throw new Error('The file picker completed, but Google did not show the attachment ' + name + '. Inspect the shared tab before retrying.');
    }

    async uploadNativeAttachment(session, data, name, signal) {
        if (this.platform !== 'win32') {
            throw new Error('Automatic upload without a file-input ref requires Windows. Attach the file manually or use a Coddy Browser version with a file-chooser action.');
        }
        const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-acp-'));
        const file = path.join(directory, name);
        try {
            fs.writeFileSync(file, data, { mode: 0o600 });
            const snapshot = await this.snapshot(session, signal);
            const addFiles = findAddFilesButton(snapshot);
            if (!addFiles?.ref) {
                const seen = (Array.isArray(snapshot?.elements) ? snapshot.elements : [])
                    .filter((element) => ['button', 'menuitem'].includes(String(element.role || element.tag || '').toLowerCase()))
                    .map((element) => String(element.name || '').trim()).filter(Boolean).slice(0, 25);
                throw new Error('Google AI Mode exposes no Add files button. Attach the file manually in the shared tab. Buttons seen: ' + JSON.stringify(seen));
            }
            await this.fillFileDialog(file, {
                signal,
                timeoutMs: this.config.nativeDialogTimeoutMs || 40000,
                onReady: () => this.browser.call(session.browserId, 'click', this.caller(session), { ref: addFiles.ref }, session.tabId, signal),
            });
            await this.waitForAttachment(session, name, signal);
        } finally {
            try {
                fs.rmSync(directory, { recursive: true, force: true });
            } catch (error) {
                console.warn('[gooddy-acp] Failed to remove temporary upload directory', { directory, error: error?.message || String(error) });
            }
        }
    }

    async uploadAttachments(session, attachments, signal) {
        if (!attachments?.length) return;
        await this.waitForInput(session, signal);
        const mode = this.config.attachmentUpload || 'auto';
        if (!['auto', 'browser', 'native'].includes(mode)) throw new Error('GOODDY_ATTACHMENT_UPLOAD must be auto, browser or native');
        if (mode === 'browser' && !this.browser.fileChooser && attachments.length > 1) throw new Error('Coddy Browser upload_file replaces the selected file; send one binary attachment per prompt in browser upload mode');
        for (const attachment of attachments) {
            const data = Buffer.isBuffer(attachment.data) ? attachment.data : Buffer.from(attachment.data || '');
            if (!data.length) throw new Error('Attachment is empty');
            if (data.length > MAX_FILE_BYTES) throw new Error('Attachment exceeds the 32 MiB browser transfer limit');
            const name = safeAttachmentName(attachment.name || 'attachment');
            // The DevTools driver finds the composer button with a page script,
            // so no full snapshot is needed (and a large history sidebar cannot
            // push the button out of it).
            let ref = '';
            if (!this.browser.canProbeText) {
                const snapshot = await this.snapshot(session, signal);
                const input = findFileInput(snapshot);
                ref = input?.ref || (this.browser.fileChooser ? (findAddFilesButton(snapshot)?.ref || '') : '');
            }
            if (mode !== 'native' && (ref || this.browser.canProbeText)) {
                await this.browser.call(session.browserId, 'upload_file', this.caller(session), { ref }, session.tabId, signal, {
                    name,
                    data: data.toString('base64'),
                });
                await this.waitForAttachment(session, name, signal);
            } else {
                await this.uploadNativeAttachment(session, data, name, signal);
            }
        }
    }

    async prompt(session, text, onChunk, signal, attachments = []) {
        const limit = Number(this.config.googlePromptMaxChars) || 8192;
        if (String(text || '').length > limit) {
            throw new Error('Google AI Mode text exceeds the configured ' + limit + '-character limit. Shorten the request or provide the details as attachments.');
        }
        await this.ensureTab(session, signal);
        session.answerImages = [];
        let initial = await this.snapshot(session, signal);
        if (requiresSignIn(initial)) {
            await this.waitForSignIn(session, signal);
            initial = await this.snapshot(session, signal);
        }
        if (requiresSignIn(initial)) throw signInError();
        try {
            await this.uploadAttachments(session, attachments, signal);
        } catch (error) {
            // If the page has no attachment channel, keep the tools usable by
            // placing the small text payloads into the prompt itself.
            const inline = inlineAttachments(attachments);
            if (!inline || String(text).length + inline.length > limit) throw error;
            text = inline + text;
        }
        let before = await this.snapshot(session, signal);
        let baseline = latestAnswer(before, this.config.responseHeading);
        if (session.restoredDialogue && !baseline) {
            const deadline = Date.now() + 5000;
            while (!baseline && Date.now() < deadline) {
                await sleep(this.config.pollIntervalMs, signal);
                before = await this.snapshot(session, signal);
                baseline = latestAnswer(before, this.config.responseHeading);
            }
        }
        if (session.restoredDialogue && !baseline) {
            throw new Error('Google did not restore the previous AI Mode answer at the saved dialogue URL. Open the dialogue manually and verify its history before continuing; no message was sent.');
        }
        session.restoredDialogue = false;
        // Bind the message, not just the dialogue: a retry of the same turn
        // must return the stored or recovered answer instead of sending the
        // query to Google a second time.
        const ledgerFile = this.config.home ? ledgerPath(this.config.home) : '';
        const chatId = session.chatId || session.parentSessionId || session.id;
        const turnIndex = Array.isArray(session.turns) ? session.turns.length : 0;
        const key = messageKey({ chatId, sessionId: session.id, turnIndex, text, attachments });
        const baselineHash = sha256(baseline);
        const entry = ledgerFile ? {
            key,
            status: 'sending',
            chatId,
            sessionId: session.id,
            turnIndex,
            text,
            baselineHash,
            dialogueUrl: session.savedUrl,
            at: new Date().toISOString(),
        } : null;
        if (ledgerFile) {
            const existing = findEntry(ledgerFile, key);
            if (existing?.status === 'answered' && existing.answer) return existing.answer;
            if (existing && (existing.status === 'sent' || existing.status === 'sending')) {
                const age = Date.now() - Date.parse(existing.at || 0);
                if (existing.status !== 'sending' || age < 120000) {
                    await this.recoverAnswer(session, existing, signal);
                }
            }
            appendEntry(ledgerFile, entry);
        }
        const inputRef = await this.waitForInput(session, signal);
        await this.browser.call(session.browserId, 'type', this.caller(session), { ref: inputRef, text, clear: true }, session.tabId, signal);

        // Wait until the composer has accepted the typed text: only then does
        // its send control become enabled and visible. Google's composer does
        // not submit on a plain Enter, so the button click is the primary path
        // and Enter stays the fallback for pages that expose no send control.
        let send = null;
        for (let attempt = 0; attempt < 20; attempt++) {
            await sleep(50, signal);
            const ready = await this.snapshot(session, signal);
            const btn = findSendButton(ready);
            if (btn?.ref && !btn.disabled) {
                send = btn;
                break;
            }
        }
        if (send?.ref) await this.browser.call(session.browserId, 'click', this.caller(session), { ref: send.ref }, session.tabId, signal);
        else await this.browser.call(session.browserId, 'press', this.caller(session), { key: 'Enter', ref: inputRef }, session.tabId, signal);

        let accepted = false;
        let submissionSnapshot;
        const submittedAt = Date.now();
        let retries = 0;
        // Google clears the composer and starts the turn with a small delay, and
        // the stop button appears late. A short fixed check reported a failure
        // while the turn was already running, so poll long enough and only
        // re-send when the text is still sitting in the input.
        const submitDeadline = Date.now() + 15000;
        while (Date.now() < submitDeadline) {
            await sleep(200, signal);
            submissionSnapshot = await this.snapshot(session, signal);
            if (requiresSignIn(submissionSnapshot)) {
                await this.waitForSignIn(session, signal);
                continue;
            }
            if (BLOCKED.test(submissionSnapshot.text || '')) {
                session.keepTabOpen = true;
                throw new Error('Google asked for a CAPTCHA or unusual-traffic check. Solve it manually in the shared browser tab; gooddy-acp will not bypass it.');
            }
            if (submissionAccepted(submissionSnapshot, before, baseline, text, this.config.responseHeading)) {
                accepted = true;
                break;
            }
            const input = findInput(submissionSnapshot);
            const queued = input && typeof input.value === 'string' && text && input.value.trim() === String(text).trim();
            if (queued && retries < 2 && Date.now() - submittedAt > 3000) {
                retries++;
                const retry = findSendButton(submissionSnapshot);
                if (retry?.ref) await this.browser.call(session.browserId, 'click', this.caller(session), { ref: retry.ref }, session.tabId, signal);
                else await this.browser.call(session.browserId, 'press', this.caller(session), { key: 'Enter', ref: inputRef }, session.tabId, signal);
            }
        }
        if (!accepted) {
            // A stale composer can keep the text without starting a turn.
            // Clear and retype it once, then send again before giving up.
            try {
                const fresh = await this.snapshot(session, signal);
                const input = findInput(fresh);
                if (input?.ref) {
                    await this.browser.call(session.browserId, 'type', this.caller(session), { ref: input.ref, text, clear: true }, session.tabId, signal);
                    await sleep(300, signal);
                    const ready = await this.snapshot(session, signal);
                    const btn = findSendButton(ready);
                    if (btn?.ref) await this.browser.call(session.browserId, 'click', this.caller(session), { ref: btn.ref }, session.tabId, signal);
                    else await this.browser.call(session.browserId, 'press', this.caller(session), { key: 'Enter', ref: input.ref }, session.tabId, signal);
                    const retryDeadline = Date.now() + 8000;
                    while (Date.now() < retryDeadline) {
                        await sleep(200, signal);
                        submissionSnapshot = await this.snapshot(session, signal);
                        if (submissionAccepted(submissionSnapshot, before, baseline, text, this.config.responseHeading)) {
                            accepted = true;
                            break;
                        }
                    }
                }
            } catch (error) {
                // Keep the original failure; this recovery is best-effort.
            }
        }
        if (!accepted) {
            throw new Error('Google did not accept the programmatic submission: the query did not leave the input and no AI Mode turn started. Inspect the shared tab before retrying.');
        }
        if (ledgerFile) updateEntry(ledgerFile, { ...entry, status: 'sent', dialogueUrl: session.savedUrl, sentAt: new Date().toISOString() });

        const deadline = Date.now() + this.config.timeoutMs;
        let previous = baseline;
        let streamed = '';
        let stable = 0;
        let sawResponse = false;
        let lastSnapshot = submissionSnapshot || before;
        while (Date.now() < deadline) {
            await sleep(this.config.pollIntervalMs, signal);
            const snapshot = await this.snapshot(session, signal);
            lastSnapshot = snapshot;
            const pageText = snapshot.text || '';
            if (requiresSignIn(snapshot)) throw signInError();
            if (!sawResponse && BLOCKED.test(pageText)) {
                session.keepTabOpen = true;
                throw new Error('Google asked for a CAPTCHA or unusual-traffic check. Solve it manually in the shared browser tab; gooddy-acp will not bypass it.');
            }
            if (/Обзор от ИИ|AI Overview/i.test(pageText) && !/Чат в режиме ИИ|AI Mode chat|AI Mode conversation/i.test(pageText)) {
                throw new Error('Google returned a regular search AI Overview instead of an AI Mode answer. Sign in to Google and retry from ' + this.config.googleUrl + '.');
            }
            const answer = latestAnswer(snapshot, this.config.responseHeading, this.config.format);
            if (!answer || answer === baseline) continue;
            sawResponse = true;
            const finalStatus = snapshot.responseComplete || FINAL.test(pageText);
            const generating = isGenerating(snapshot);
            const done = (finalStatus && stable >= 1) || (!generating && stable >= 2);
            const target = done ? answer : stableMarkdownPrefix(answer);
            if (target.startsWith(streamed) && target.length > streamed.length) {
                const delta = target.slice(streamed.length);
                streamed = target;
                onChunk?.(delta);
            } else if (!streamed && target) {
                streamed = target;
                onChunk?.(target);
            }
            if (answer === previous) stable++;
            else stable = 0;
            previous = answer;

            if (done) {
                session.answerImages = answerImagesOf(snapshot);
                if (snapshot.url) saveCurrentDialogue(this.config.home, session, snapshot.url);
                if (ledgerFile) updateEntry(ledgerFile, { ...entry, status: 'answered', answer, answerHash: sha256(answer), answeredAt: new Date().toISOString() });
                return answer;
            }
        }
        throw new Error('Google AI Mode did not finish within ' + Math.round(this.config.timeoutMs / 1000) + ' seconds. Inspect the shared tab before retrying. ' + snapshotDiagnostics(lastSnapshot));
    }

    async recoverAnswer(session, entry, signal) {
        const deadline = Date.now() + Math.min(Number(this.config.timeoutMs) || 240000, 60000);
        while (Date.now() < deadline) {
            const snapshot = await this.snapshot(session, signal);
            const answer = latestAnswer(snapshot, this.config.responseHeading, this.config.format);
            if (answer && sha256(answer) !== entry.baselineHash) {
                updateEntry(ledgerPath(this.config.home), {
                    ...entry,
                    status: 'answered',
                    answer,
                    answerHash: sha256(answer),
                    answeredAt: new Date().toISOString(),
                });
                return answer;
            }
            await sleep(this.config.pollIntervalMs, signal);
        }
        throw new Error('The message was already sent to Google AI Mode, but its answer was not found in the dialogue. Open the dialogue and check it manually; gooddy-acp will not send it again.');
    }

    async rotate(session, seed, onChunk, signal, attachments = []) {
        const previousTabId = session.tabId;
        const previousUrl = session.savedUrl;
        const previousDialogueUrl = session.dialogueUrl;
        const newTabId = await this.openNewTab(session, signal);
        session.tabId = newTabId;
        session.restoredDialogue = false;
        try {
            const answer = await this.prompt(session, seed, onChunk, signal, attachments);
            if (previousTabId) {
                try {
                    await this.closeTab(session, previousTabId, signal);
                    releaseDialogue(session.id, previousUrl);
                } catch (error) {
                    console.warn('[gooddy-acp] Failed to close previous tab during rotate', { tabId: previousTabId, error: error?.message || String(error) });
                }
            }
            return answer;
        } catch (error) {
            await this.closeTab(session, newTabId, signal).catch((error) => {
                console.warn('[gooddy-acp] Failed to close new tab after rotate failure', { tabId: newTabId, error: error?.message || String(error) });
            });
            releaseDialogue(session.id, session.savedUrl);
            session.tabId = previousTabId;
            session.savedUrl = previousUrl;
            session.dialogueUrl = previousDialogueUrl;
            throw error;
        }
    }

    async closeTab(session, tabId, signal) {
        if (!session.browserId || !tabId) return;
        await this.browser.call(session.browserId, 'close_tab', this.caller(session), {}, tabId, signal);
    }

    async close(session, signal) {
        const tabId = session.tabId;
        try {
            if (!session.keepTabOpen) {
                await this.closeTab(session, tabId, signal);
            }
            session.tabId = 0;
        } finally {
            releaseDialogue(session.id, session.savedUrl);
        }
    }


    async dispose() {
        if (typeof this.browser.dispose === 'function') {
            await this.browser.dispose();
            return;
        }
        if (this.browser.connection) this.browser.connection.close();
        this.browser.sessions?.clear();
    }
}

module.exports = {
    GoogleAiMode,
    extractLatestResponse,
    latestAnswer,
    answerImagesOf,
    stableMarkdownPrefix,
    findInput,
    findSendButton,
    findFileInput,
    findAddFilesButton,
    findSignInButton,
    requiresSignIn,
    isAiModeUrl,
    safeSessionId,
    warnDegradedExtraction,
    resetDegradedExtractionWarnings,
    snapshotDiagnostics,
    countVisibleButtons,
    countVisibleInputs,
    extractionStrategyOf,
};