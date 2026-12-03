const fs = require('fs');
const os = require('os');
const path = require('path');
const { CdpConnection, sleep } = require('./cdp');
const { ensureChrome, desktopUrl, terminate } = require('./chrome');
const { MARKDOWN_SOURCE, IMAGES_SOURCE } = require('./page-markdown');
const { createSelectors, selectorsToScript } = require('./google-selectors');

const UPLOAD_DIR = path.join(os.tmpdir(), 'gooddy-acp-uploads');
const SELECTORS_INLINE = selectorsToScript(createSelectors());

// Scripted lookups for the attachment flow. Google's composer has no file
// input until its attachment menu is used, and a snapshot can lose the button
// when the history sidebar fills the element budget. Both clicks therefore run
// as page scripts, and the hidden input Google then creates is filled through
// DOM.setFileInputFiles without any native file dialog.
const ATTACH_BUTTON_EXPRESSION = String.raw`(() => {
    const el = [...document.querySelectorAll('button,[role="button"]')].find((node) => {
        const name = String(node.getAttribute('aria-label') || node.innerText || '').trim();
        return /^(?:Добавьте файлы|Добавить файлы|Добавить изображения|Добавить файл|Add files|Add images)/i.test(name)
            && node.getBoundingClientRect().width > 0;
    });
    return el || null;
})()`;

const ADD_FILES_ITEM_EXPRESSION = String.raw`(() => {
    const el = [...document.querySelectorAll('[role="menuitem"],button,[role="button"]')].find((node) => {
        const name = String(node.innerText || node.getAttribute('aria-label') || '').trim();
        return /^(?:Добавить файлы|Add files)$/i.test(name) && node.getBoundingClientRect().width > 0;
    });
    return el || null;
})()`;

function isCoddyDesktopUrl(value, home) {
    const url = String(value || '');
    if (!url) return false;
    const configured = desktopUrl(home);
    if (configured) {
        try {
            if (new URL(url).origin === new URL(configured).origin) return true;
        } catch (error) {
            // Ignore invalid configured desktop URL.
        }
    }
    return /^https?:\/\/(?:127\.0\.0\.1|localhost|\[::1\])(?::\d+)?\/desktop(?:\/|$|[?#])/i.test(url);
}

const SNAPSHOT_SCRIPT = String.raw`(() => {
    const MAX_ELEMENTS = 600;
    const MAX_TEXT = 200000;
${MARKDOWN_SOURCE}
${IMAGES_SOURCE}
${SELECTORS_INLINE}
    const shadowTexts = [];
    const elements = [];
    const refs = (window.__gooddyRefs = window.__gooddyRefs || []);
    if (refs.length > 4000) refs.length = 0;
    const seen = new Set();
    const clean = (value) => String(value == null ? '' : value).replace(/\s+/g, ' ').trim();
    const nameOf = (el) => {
        const values = [
            el.getAttribute && el.getAttribute('aria-label'),
            el.getAttribute && el.getAttribute('placeholder'),
            el.getAttribute && el.getAttribute('title'),
            el.getAttribute && el.getAttribute('alt'),
            el.innerText,
            el.value,
        ];
        for (const value of values) {
            const text = clean(value);
            if (text) return text.slice(0, 400);
        }
        return '';
    };
    const roleOf = (el) => {
        const explicit = el.getAttribute && el.getAttribute('role');
        if (explicit) return String(explicit).toLowerCase();
        const tag = el.tagName.toLowerCase();
        if (tag === 'a') return 'link';
        if (tag === 'button' || tag === 'summary') return 'button';
        if (tag === 'textarea') return 'textbox';
        if (tag === 'input') {
            const type = String(el.type || 'text').toLowerCase();
            if (type === 'file') return 'file';
            if (type === 'button' || type === 'submit' || type === 'reset') return 'button';
            if (type === 'checkbox') return 'checkbox';
            if (type === 'radio') return 'radio';
            return 'textbox';
        }
        if (el.isContentEditable) return 'textbox';
        return '';
    };
    const visit = (root) => {
        let nodes;
        try {
            nodes = root.querySelectorAll('*');
        } catch (error) {
            return;
        }
        for (const el of nodes) {
            if (elements.length >= MAX_ELEMENTS) return;
            if (seen.has(el)) continue;
            seen.add(el);
            if (el.shadowRoot) {
                const shadowText = el.shadowRoot.textContent;
                if (shadowText) shadowTexts.push(clean(shadowText));
                visit(el.shadowRoot);
            }
            const role = roleOf(el);
            const tag = el.tagName.toLowerCase();
            if (!role && !['input', 'textarea', 'select', 'button', 'a'].includes(tag)) continue;
            let index = refs.indexOf(el);
            if (index < 0) {
                refs.push(el);
                index = refs.length - 1;
            }
            const ref = String(index);
            if (el.setAttribute) el.setAttribute('data-gooddy-ref', ref);
            const box = el.getBoundingClientRect();
            elements.push({
                ref,
                role,
                tag,
                type: String(el.type || (el.getAttribute && el.getAttribute('type')) || '').toLowerCase(),
                name: nameOf(el),
                value: String((el.value ?? (el.isContentEditable ? el.textContent : '')) || '').slice(0, 8192),
                disabled: Boolean(el.disabled),
                width: Math.round(box.width),
                height: Math.round(box.height),
            });
        }
    };
    visit(document);
    const bodyText = document.body ? document.body.innerText : '';
    const text = [bodyText].concat(shadowTexts).join('\n').slice(0, MAX_TEXT);
    const __selectors = (typeof GOODDY_SELECTORS !== 'undefined') ? GOODDY_SELECTORS : {};
    const __primarySelector = (__selectors.primary && __selectors.primary.heading) || 'h3[data-ignore-copy]';
    const __primaryContainerSelector = (__selectors.primary && __selectors.primary.container) || '[data-subtree="aimfl"]';
    const __completeAttribute = (__selectors.primary && __selectors.primary.completeAttribute) || 'data-complete';
    const __completeValue = (__selectors.primary && __selectors.primary.completeValue) || 'true';
    const __semanticSelectors = (__selectors.semantic && __selectors.semantic.headings && Array.isArray(__selectors.semantic.headings)) ? __selectors.semantic.headings : ['[role="heading"]', 'h2', 'h3'];
    const __semanticSelector = __semanticSelectors.join(', ');
    const __headingSource = (__selectors.patterns && __selectors.patterns.responseHeading && __selectors.patterns.responseHeading.source) || '^(?:Ответ в режиме ИИ|AI Mode response|AI response).*$';
    const __headingFlags = (__selectors.patterns && __selectors.patterns.responseHeading && __selectors.patterns.responseHeading.flags) || 'i';
    const __headingRe = new RegExp(__headingSource, __headingFlags);
    const __cleanHeading = (value) => String(value == null ? '' : value).replace(/\s+/g, ' ').trim();
    let strategyUsed = 'text-fallback';
    let matchedHeading = '';
    let matchedContainer = '';
    let hasCompleteAttr = false;
    let responseHeading = null;
    let responseRoot = null;
    const primaryHeadings = Array.from(document.querySelectorAll(__primarySelector))
        .filter((element) => __headingRe.test(element.innerText || ''));
    if (primaryHeadings.length) {
        responseHeading = primaryHeadings.pop();
        responseRoot = responseHeading?.parentElement || null;
        strategyUsed = 'primary';
        matchedHeading = __cleanHeading(responseHeading?.innerText || responseHeading?.textContent || '');
        matchedContainer = __primaryContainerSelector;
        hasCompleteAttr = Boolean(responseHeading?.getAttribute(__completeAttribute) === __completeValue
            && responseRoot?.getAttribute(__completeAttribute) === __completeValue);
    }
    if (!responseHeading) {
        const semanticHeadings = Array.from(document.querySelectorAll(__semanticSelector))
            .filter((element) => __headingRe.test(element.innerText || '') || __headingRe.test(element.textContent || ''));
        if (semanticHeadings.length) {
            responseHeading = semanticHeadings.pop();
            responseRoot = responseHeading?.parentElement || null;
            strategyUsed = 'semantic';
            matchedHeading = __cleanHeading(responseHeading?.innerText || responseHeading?.textContent || '');
            matchedContainer = __semanticSelector;
            hasCompleteAttr = false;
        }
    }
    const subtrees = (strategyUsed === 'primary' && responseRoot)
        ? Array.from(responseRoot.querySelectorAll(__primaryContainerSelector))
            .filter((element) => !element.parentElement?.closest(__primaryContainerSelector))
        : [];
    const aiResponse = subtrees.map((element) => element.innerText || '').join('\n').trim().slice(0, MAX_TEXT);
    const responseComplete = strategyUsed === 'primary'
        ? Boolean(responseHeading?.getAttribute(__completeAttribute) === __completeValue
            && responseRoot?.getAttribute(__completeAttribute) === __completeValue)
        : false;
    let aiMarkdown = '';
    try {
        aiMarkdown = responseRoot ? gooddyMarkdownOf(responseRoot).slice(0, MAX_TEXT) : '';
    } catch (error) {
        aiMarkdown = '';
    }
    let aiImages = [];
    try {
        aiImages = responseRoot ? gooddyImagesOf(responseRoot) : [];
    } catch (error) {
        aiImages = [];
    }
    return { url: location.href, title: document.title, text, elements, aiResponse, aiMarkdown, aiImages, responseComplete, meta: { strategyUsed, matchedHeading, matchedContainer, hasCompleteAttr } };
})()`;

function resolveExpression(ref) {
    return String.raw`(() => {
    const ref = ${JSON.stringify(String(ref))};
    const refs = window.__gooddyRefs || [];
    const cached = refs[Number(ref)];
    if (cached && cached.isConnected) return cached;
    return document.querySelector('[data-gooddy-ref="' + ref + '"]') || null;
})()`;
}

function clickExpression(ref) {
    return String.raw`(() => {
    const el = ${resolveExpression(ref)};
    if (!el) return { ok: false };
    el.scrollIntoView({ block: 'center', inline: 'center' });
    const box = el.getBoundingClientRect();
    return { ok: true, x: box.left + box.width / 2, y: box.top + box.height / 2, width: box.width, height: box.height };
})()`;
}

function typeExpression(ref) {
    return String.raw`(() => {
    const el = ${resolveExpression(ref)};
    if (!el) return { ok: false };
    el.scrollIntoView({ block: 'center' });
    el.focus();
    const tag = el.tagName.toLowerCase();
    if (tag === 'input' || tag === 'textarea') {
        const descriptor = Object.getOwnPropertyDescriptor(el.constructor.prototype, 'value');
        if (descriptor && descriptor.set) descriptor.set.call(el, '');
        else el.value = '';
        el.dispatchEvent(new Event('input', { bubbles: true }));
        return { ok: true };
    }
    if (el.isContentEditable) {
        const range = document.createRange();
        range.selectNodeContents(el);
        const selection = window.getSelection();
        selection.removeAllRanges();
        selection.addRange(range);
        return { ok: true };
    }
    return { ok: true };
})()`;
}

function elementKindExpression() {
    return String.raw`function () {
    const tag = this.tagName ? this.tagName.toLowerCase() : '';
    return { tag, type: String(this.type || '').toLowerCase() };
}`;
}

function prepareUploadDirectory() {
    try {
        fs.rmSync(UPLOAD_DIR, { recursive: true, force: true });
    } catch {}
    fs.mkdirSync(UPLOAD_DIR, { recursive: true });
}

/**
 * Drives a Chrome instance over the DevTools protocol with the same interface
 * the Google AI Mode flow expects: list, call, setup and dispose.
 */
class CdpBrowser {
    constructor(config, dependencies = {}) {
        this.config = config;
        this.fileChooser = true;
        this.canProbeText = true;
        this.ensureChrome = dependencies.ensureChrome || ensureChrome;
        this.Connection = dependencies.Connection || CdpConnection;
        this.connection = null;
        this.sessions = new Map();
        this.targets = new Map();
        this.numbers = new Map();
        this.nextNumber = 1;
        this.uploadsReady = false;
    }

    async connect(signal) {
        if (this.connection && !this.connection.closed) return this.connection;
        const version = await this.ensureChrome(this.config, signal);
        const connection = new this.Connection(version.webSocketDebuggerUrl);
        await connection.open(15000, signal);
        this.connection = connection;
        this.launchedPid = Number(version?.launchedPid) || 0;
        // A headless browser started for this agent must not outlive it, even
        // when the process is stopped without a clean ACP shutdown.
        if (this.launchedPid) {
            const pid = this.launchedPid;
            process.once('exit', () => {
                try {
                    terminate(pid);
                } catch {}
            });
        }
        this.sessions.clear();
        return connection;
    }

    /**
     * Chrome opens a Google tab in a separate window when the Coddy desktop
     * window is an application window. That new window comes to the front and
     * hides Coddy, so minimize it and bring the Coddy tab back. When there is no
     * Coddy window (gooddy-acp's own browser starts minimized, and a user's
     * browser must not be touched), nothing is changed.
     */
    async keepCoddyForeground(connection, createdTargetId) {
        if (this.config.headless) return;
        if (this.config.keepCoddyForeground === false) return;
        const { targetInfos } = await connection.send('Target.getTargets').catch(() => ({}));
        const pages = (targetInfos || []).filter((info) => info.type === 'page');
        const coddy = pages.find((info) => isCoddyDesktopUrl(info.url, this.config.home));
        if (!coddy) return;
        const createdWindow = await connection.send('Browser.getWindowForTarget', { targetId: createdTargetId }).catch(() => null);
        const coddyWindow = await connection.send('Browser.getWindowForTarget', { targetId: coddy.targetId }).catch(() => null);
        if (createdWindow?.windowId && (!coddyWindow?.windowId || createdWindow.windowId !== coddyWindow.windowId)) {
            await connection.send('Browser.setWindowBounds', {
                windowId: createdWindow.windowId,
                bounds: { windowState: 'minimized' },
            }).catch(() => {});
        }
        if (coddyWindow?.windowId) {
            if (coddyWindow.bounds?.windowState === 'minimized') {
                await connection.send('Browser.setWindowBounds', {
                    windowId: coddyWindow.windowId,
                    bounds: { windowState: 'normal' },
                }).catch(() => {});
            }
            await connection.send('Target.activateTarget', { targetId: coddy.targetId }).catch(() => {});
        }
    }

    async isProtectedTarget(connection, targetId) {
        const { targetInfos } = await connection.send('Target.getTargets').catch(() => ({}));
        const info = (targetInfos || []).find((item) => item.targetId === targetId);
        return Boolean(info && isCoddyDesktopUrl(info.url, this.config.home));
    }

    numberOf(targetId) {
        const known = this.numbers.get(targetId);
        if (known) return known;
        const number = this.nextNumber++;
        this.numbers.set(targetId, number);
        this.targets.set(number, targetId);
        return number;
    }

    targetIdOf(tabId) {
        const targetId = this.targets.get(Number(tabId));
        if (!targetId) throw new Error('Chrome no longer has the tab gooddy-acp opened');
        return targetId;
    }

    async attach(targetId, signal) {
        const known = this.sessions.get(targetId);
        if (known) return known;
        const connection = await this.connect(signal);
        const sessionId = await connection.attach(targetId, signal);
        const session = { sessionId, targetId };
        this.sessions.set(targetId, session);
        if (this.config.blockMedia) {
            // Google AI Mode needs the DOM and its scripts, not video, audio or
            // remote fonts. Blocking them cuts the page weight and render time.
            await connection.send('Network.enable', {}, sessionId).catch(() => {});
            await connection.send('Network.setBlockedURLs', {
                urls: ['*.mp4', '*.webm', '*.mp3', '*.ogg', '*.woff', '*.woff2', '*.ttf', '*.otf'],
            }, sessionId).catch(() => {});
        }
        return session;
    }

    async evaluate(session, expression, options = {}) {
        const connection = this.connection;
        const byValue = options.byValue !== false;
        const retries = options.retries ?? 40;
        const delay = options.delay ?? 250;
        for (let attempt = 0; ; attempt++) {
            try {
                const response = await connection.send('Runtime.evaluate', {
                    expression,
                    returnByValue: byValue,
                    awaitPromise: true,
                    userGesture: true,
                    silent: true,
                }, session.sessionId);
                if (response.exceptionDetails) {
                    const description = response.exceptionDetails.exception?.description
                        || response.exceptionDetails.text
                        || 'Page evaluation failed';
                    throw new Error(description);
                }
                return response.result;
            } catch (error) {
                // A closed tab makes the attached CDP session invalid; retrying
                // the same session id cannot succeed. Fail fast so the provider
                // can reopen the saved dialogue instead of waiting out the retry
                // budget and surfacing the raw CDP message.
                if (/Target closed|Session with given id not found/i.test(error.message)) {
                    this.sessions.delete(session.targetId);
                    throw error;
                }
                const transient = /Cannot find context|Execution context was destroyed|No frame|Inspected target navigated/i.test(error.message);
                if (!transient || attempt >= retries) throw error;
                await sleep(delay, options.signal);
            }
        }
    }

    async evaluateValue(session, expression, signal) {
        const result = await this.evaluate(session, expression, { byValue: true, signal });
        return result?.value;
    }

    async objectIdOf(session, ref, signal) {
        const result = await this.evaluate(session, resolveExpression(ref), { byValue: false, signal });
        return result?.objectId || '';
    }

    async list(caller, signal) {
        const connection = await this.connect(signal);
        const { targetInfos } = await connection.send('Target.getTargets');
        const tabs = (Array.isArray(targetInfos) ? targetInfos : [])
            .filter((info) => info.type === 'page' && !/^devtools:\/\//i.test(String(info.url || '')))
            .map((info) => ({
                id: this.numberOf(info.targetId),
                url: info.url || '',
                title: info.title || '',
                yours: true,
            }));
        return [{ id: 'cdp', name: 'Chrome (DevTools)', tabs }];
    }

    async setup() {
        await this.connect();
        return { key_set: true, connected: [{ id: 'cdp', name: 'Chrome (DevTools)' }] };
    }

    // The provider may have launched its own Chrome. Closing the DevTools
    // socket is not enough: that browser must not outlive the agent.
    async dispose() {
        this.connection?.close();
        this.connection = null;
        this.sessions.clear();
        if (this.launchedPid) {
            const pid = this.launchedPid;
            this.launchedPid = 0;
            terminate(pid);
        }
    }

    async call(browserId, action, caller, params = {}, tabId, signal, file) {
        const connection = await this.connect(signal);
        if (action === 'open_tab') {
            const { targetInfos } = await connection.send('Target.getTargets');
            const contextId = (targetInfos || []).find((info) => info.browserContextId)?.browserContextId;
            const targetParams = {
                url: params.url || 'about:blank',
                newWindow: Boolean(params.foreground),
                background: !params.foreground,
                ...(contextId ? { browserContextId: contextId } : {}),
            };
            let created;
            try {
                created = await connection.send('Target.createTarget', targetParams);
            } catch (error) {
                if (!/no browser is open/i.test(error.message)) throw error;
                created = await connection.send('Target.createTarget', { ...targetParams, newWindow: true });
            }
            const targetId = created.targetId;
            if (!targetId) throw new Error('Chrome did not open a tab');
            if (params.foreground) {
                // A sign-in window must be visible and in front; the Coddy
                // desktop tab stays where it is.
                await connection.send('Target.activateTarget', { targetId }).catch(() => {});
                const window = await connection.send('Browser.getWindowForTarget', { targetId }).catch(() => null);
                if (window?.windowId) {
                    await connection.send('Browser.setWindowBounds', {
                        windowId: window.windowId,
                        bounds: { windowState: 'normal' },
                    }).catch(() => {});
                }
            } else {
                await this.keepCoddyForeground(connection, targetId);
            }
            await this.attach(targetId, signal);
            return { tabId: this.numberOf(targetId) };
        }
        if (action === 'list_tabs') {
            return { tabs: (await this.list(caller, signal))[0].tabs };
        }
        const targetId = this.targetIdOf(tabId);
        if (action === 'close_tab') {
            if (await this.isProtectedTarget(connection, targetId)) {
                throw new Error('gooddy-acp will not close the Coddy desktop window');
            }
            await connection.send('Target.closeTarget', { targetId });
            this.sessions.delete(targetId);
            this.numbers.delete(targetId);
            this.targets.delete(Number(tabId));
            return { ok: true };
        }
        const session = await this.attach(targetId, signal);
        switch (action) {
            case 'ping': {
                // A tab the user closed keeps its number, but its CDP session is
                // gone. One trivial evaluation tells a live tab from a dead one.
                await this.evaluateValue(session, 'true', signal);
                return { ok: true };
            }
            case 'snapshot':
                return await this.snapshot(session, signal);
            case 'click':
                return await this.click(session, params.ref, signal);
            case 'type':
                return await this.type(session, params.ref, params.text || '', signal);
            case 'press':
                return await this.press(session, params.key, params.ref, signal);
            case 'screenshot':
                return { data: await this.screenshot(session, signal) };
            case 'upload_file':
                return await this.uploadFile(session, params.ref, file, signal);
            case 'has_text':
                return { found: await this.hasText(session, String(params.text || ''), signal) };
            case 'answer_dom':
                return await this.evaluateValue(session, ANSWER_DOM_SCRIPT, signal);
            default:
                throw new Error('gooddy-acp does not support the browser action ' + action + ' over DevTools');
        }
    }

    async snapshot(session, signal) {
        const snapshot = await this.evaluateValue(session, SNAPSHOT_SCRIPT, signal);
        if (!snapshot || typeof snapshot !== 'object') throw new Error('Chrome returned no page snapshot');
        return snapshot;
    }

    async hasText(session, text, signal) {
        if (!text) return false;
        return (await this.evaluateValue(
            session,
            '(document.body.innerText || \'\').includes(' + JSON.stringify(String(text)) + ')',
            signal,
        )) === true;
    }

    async click(session, ref, signal) {
        const result = await this.evaluateValue(session, String.raw`(() => {
    const el = ${resolveExpression(ref)};
    if (!el) return { ok: false };
    el.scrollIntoView({ block: 'center', inline: 'nearest', behavior: 'instant' });
    const event = new MouseEvent('click', { bubbles: true, cancelable: true, view: window });
    if (typeof el.click === 'function') el.click();
    else el.dispatchEvent(event);
    return { ok: true };
})()`, signal);
        if (!result?.ok) throw new Error('The page element is gone; gooddy-acp will take a fresh snapshot and retry');
        return { ok: true };
    }

    async type(session, ref, text, signal) {
        const prepared = await this.evaluateValue(session, typeExpression(ref), signal);
        if (!prepared?.ok) throw new Error('The page input is gone; gooddy-acp will take a fresh snapshot and retry');
        if (text) {
            // A programmatic value assignment is invisible to rich composers such
            // as Google AI Mode: its send control stays disabled and Enter does
            // nothing. Text inserted through the browser input pipeline is seen
            // exactly like typing, so try that first and fall back to the DOM
            // assignment only when the field did not take the text.
            await this.connection.send('Input.insertText', { text }, session.sessionId);
            const actual = await this.evaluateValue(session, String.raw`(() => {
    const el = ${resolveExpression(ref)};
    if (!el) return null;
    return String(el.value ?? (el.isContentEditable ? el.textContent : '') ?? '');
})()`, signal);
            const expected = String(text).replace(/\r\n/g, '\n');
            if (typeof actual !== 'string' || actual.replace(/\r\n/g, '\n') !== expected) {
                await this.evaluate(session, String.raw`(() => {
    const el = ${resolveExpression(ref)};
    if (!el) return { ok: false };
    const tag = el.tagName.toLowerCase();
    if (tag === 'input' || tag === 'textarea') {
        const descriptor = Object.getOwnPropertyDescriptor(el.constructor.prototype, 'value');
        if (descriptor && descriptor.set) descriptor.set.call(el, ${JSON.stringify(text)});
        else el.value = ${JSON.stringify(text)};
        el.dispatchEvent(new Event('input', { bubbles: true }));
        el.dispatchEvent(new Event('change', { bubbles: true }));
    } else if (el.isContentEditable) {
        el.textContent = ${JSON.stringify(text)};
        el.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertText', data: ${JSON.stringify(text)} }));
    }
    return { ok: true };
})()`, { byValue: true, signal });
            }
        }
        return { ok: true };
    }

    async press(session, key, ref, signal) {
        const name = String(key || 'Enter');
        if (name !== 'Enter') throw new Error('gooddy-acp only supports programmatic Enter submission');
        if (ref) {
            const focused = await this.evaluateValue(session, String.raw`(() => {
    const el = ${resolveExpression(ref)};
    if (!el) return { ok: false };
    el.focus();
    return { ok: true };
})()`, signal);
            if (!focused?.ok) throw new Error('The page input is gone; gooddy-acp will take a fresh snapshot and retry');
        }
        // A real Enter through the browser input pipeline, not a synthetic DOM
        // event: Google ignores untrusted key events, and on a page that already
        // has answers the visible send button may belong to the top search bar.
        await this.connection.send('Input.dispatchKeyEvent', {
            type: 'rawKeyDown', key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13,
        }, session.sessionId);
        await this.connection.send('Input.dispatchKeyEvent', {
            type: 'keyUp', key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13,
        }, session.sessionId);
        return { ok: true };
    }

    async screenshot(session, signal) {
        const response = await this.connection.send('Page.captureScreenshot', {
            format: 'png',
            captureBeyondViewport: true,
            fromSurface: true,
        }, session.sessionId);
        if (!response?.data) throw new Error('Chrome returned no screenshot data');
        return response.data;
    }

    writeUpload(name, data) {
        if (!this.uploadsReady) {
            prepareUploadDirectory();
            this.uploadsReady = true;
        }
        const safe = path.basename(String(name || 'attachment').replace(/\\/g, '/')) || 'attachment';
        const file = path.join(UPLOAD_DIR, Date.now().toString(36) + '-' + safe);
        fs.writeFileSync(file, data, { mode: 0o600 });
        return file;
    }

    async findMenuItem(session, signal) {
        for (let attempt = 0; attempt < 12; attempt++) {
            const snapshot = await this.snapshot(session, signal);
            const elements = Array.isArray(snapshot.elements) ? snapshot.elements : [];
            const exact = elements.find((element) => /^(?:добавить файлы|add files)$/i.test(String(element.name || '').trim()));
            if (exact) return exact;
            const loose = elements.find((element) => {
                const role = String(element.role || '').toLowerCase();
                const name = String(element.name || '').trim();
                return (role === 'menuitem' || role === 'button')
                    && /файл|file/i.test(name)
                    && !/изображени|image|инструмент|tool|модел|model/i.test(name);
            });
            if (loose) return loose;
            await sleep(300, signal);
        }
        return null;
    }
	
	async findFileInputElement(session, signal) {
        const snapshot = await this.snapshot(session, signal);
        const input = (snapshot.elements || []).find(
            (el) => el.tag === 'input' && el.type === 'file'
        );
        if (!input) return '';
        return this.objectIdOf(session, input.ref, signal);
    }

    async fileInputObjectId(session, ref, signal) {
        const objectId = await this.objectIdOf(session, ref, signal);
        if (!objectId) return '';
        const kind = await this.connection.send('Runtime.callFunctionOn', {
            objectId,
            functionDeclaration: elementKindExpression(),
            returnByValue: true,
            silent: true,
        }, session.sessionId).then((response) => response.result?.value).catch(() => null);
        return kind?.tag === 'input' && kind.type === 'file' ? objectId : '';
    }

    async findAttachmentButtonRef(session, signal) {
        // A ref from an older snapshot may point at a detached node after the
        // composer re-renders, and clicking a detached node silently does
        // nothing, so the button is looked up again right before every click.
        const snapshot = await this.snapshot(session, signal).catch(() => null);
        const elements = Array.isArray(snapshot?.elements) ? snapshot.elements : [];
        const button = elements.find((element) => {
            const role = String(element.role || element.tag || '').toLowerCase();
            const name = String(element.name || '').trim();
            return !element.disabled
                && ['button', 'menuitem'].includes(role)
                && /^(?:добавьте файлы|добавить файлы|добавить изображения|добавить файл|добавить файлы, инструменты|add files|add images|add files, tools)/i.test(name);
        });
        return button?.ref || '';
    }

    async elementByScript(session, expression, signal) {
        const result = await this.evaluate(session, expression, { byValue: false, signal });
        return result?.objectId || '';
    }

    async clickByScript(session, expression, signal) {
        return (await this.evaluateValue(
            session,
            '(() => { const el = ' + expression + '; if (!el) return false; el.click(); return true; })()',
            signal,
        )) === true;
    }

    async attachmentMenuOpen(session, signal) {
        return (await this.evaluateValue(session, 'Boolean(' + ADD_FILES_ITEM_EXPRESSION + ')', signal).catch(() => false)) === true;
    }

    async waitUntil(check, timeoutMs, intervalMs, signal) {
        const deadline = Date.now() + timeoutMs;
        while (Date.now() < deadline) {
            if (await check()) return true;
            await sleep(intervalMs, signal);
        }
        return false;
    }

    // The input Google adds after the menu item is hidden (0x0), so a visible
    // element snapshot never sees it; a DOM query finds it and
    // DOM.setFileInputFiles fills it without opening a native dialog.
    async setFileOnInput(session, target, signal) {
        const objectId = await this.elementByScript(
            session,
            '(() => { const list = document.querySelectorAll(\'input[type=file]\'); return list.length ? list[list.length - 1] : null; })()',
            signal,
        );
        if (!objectId) return false;
        await this.connection.send('DOM.setFileInputFiles', { files: [target], objectId }, session.sessionId);
        return true;
    }

    async uploadFile(session, ref, file, signal) {
        if (!file?.data) throw new Error('Chrome upload needs the file contents');
        const data = Buffer.from(String(file.data), 'base64');
        if (!data.length) throw new Error('Attachment is empty');
        const target = this.writeUpload(file.name, data);
        const sessionId = session.sessionId;

        // 1. A ref that already points at an input[type=file] is filled directly.
        const direct = await this.fileInputObjectId(session, ref, signal).catch(() => '');
        if (direct) {
            await this.connection.send('DOM.setFileInputFiles', { files: [target], objectId: direct }, sessionId);
            return { ok: true, file: path.basename(target) };
        }

        // 2. Google's composer has no file input until its attachment menu is
        // used. Both clicks run as page scripts, so no mouse input, snapshot
        // refs or native file dialog are involved, and a re-render or a large
        // history sidebar cannot hide the button from the flow.
        await this.connection.send('Page.setInterceptFileChooserDialog', { enabled: true }, sessionId);
        try {
            let reason = 'no file input and no file chooser';
            for (let attempt = 0; attempt < 3; attempt++) {
                const chooser = this.connection.waitFor('Page.fileChooserOpened', sessionId, 6000, signal).catch(() => null);
                if (!(await this.attachmentMenuOpen(session, signal))) {
                    await this.clickByScript(session, ATTACH_BUTTON_EXPRESSION, signal).catch(() => false);
                    // React to the menu instead of sleeping a fixed slice: a
                    // slow render is waited out, a fast one costs one poll.
                    await this.waitUntil(() => this.attachmentMenuOpen(session, signal), 2000, 50, signal);
                }
                await this.clickByScript(session, ADD_FILES_ITEM_EXPRESSION, signal).catch(() => false);

                // Google's menu creates a hidden input and normally raises no
                // file chooser event. Poll for the input immediately and take a
                // chooser event only if it arrives, instead of waiting a fixed
                // slice for either one.
                let opened = null;
                chooser.then((value) => { opened = value; }).catch(() => {});
                const deadline = Date.now() + 4000;
                while (Date.now() < deadline) {
                    if (opened?.backendNodeId) {
                        await this.connection.send('DOM.setFileInputFiles', { files: [target], backendNodeId: opened.backendNodeId }, sessionId);
                        return { ok: true, file: path.basename(target) };
                    }
                    if (await this.setFileOnInput(session, target, signal).catch(() => false)) {
                        return { ok: true, file: path.basename(target) };
                    }
                    await sleep(50, signal);
                }
                reason = 'the attachment menu produced no file input';
                // Drop focus so a menu left open by the first attempt is closed
                // before the retry toggles it again.
                await this.evaluateValue(session, '(() => { try { document.activeElement && document.activeElement.blur(); document.body.click(); } catch (error) {} return true; })()', signal).catch(() => {});
                await sleep(100, signal);
            }
            throw new Error('Chrome did not expose a file input for the attachment: ' + reason + '. Open the Google tab and attach the file manually, then retry.');
        } finally {
            await this.connection.send('Page.setInterceptFileChooserDialog', { enabled: false }, sessionId).catch(() => {});
        }
    }

    close() {
        this.connection?.close();
        this.connection = null;
        this.sessions.clear();
    }
}

// A diagnostic probe for `gooddy-acp inspect`: it reports how the answer is
// really marked up, so a Google layout change is met with a selector taken from
// the page instead of a guess.
const ANSWER_DOM_SCRIPT = String.raw`(() => {
    const headingRe = /^(?:Ответ в режиме ИИ|Ответ ИИ|AI Mode response|AI response).*$/i;
    const finalRe = /Ответ от режима ИИ готов|AI Mode response is ready/i;
    const describe = (el) => {
        const attrs = {};
        for (const attribute of el.attributes || []) attrs[attribute.name] = String(attribute.value).slice(0, 100);
        const text = String(el.innerText || '').replace(/\s+/g, ' ').trim();
        return {
            tag: el.tagName.toLowerCase(),
            id: el.id || '',
            cls: String(el.className || '').slice(0, 140),
            role: el.getAttribute('role') || '',
            attrs,
            children: el.childElementCount,
            textLength: text.length,
            textHead: text.slice(0, 160),
        };
    };
    const report = { url: location.href, title: document.title, dataSubtrees: [], headings: [], ignoreCopy: [], footerChain: [] };
    for (const el of document.querySelectorAll('[data-subtree]')) report.dataSubtrees.push(describe(el));
    for (const el of document.querySelectorAll('h1, h2, h3, h4, [role="heading"]')) {
        if (headingRe.test(el.innerText || el.textContent || '')) report.headings.push(describe(el));
    }
    for (const el of document.querySelectorAll('[data-ignore-copy]')) report.ignoreCopy.push(describe(el));
    let footer = null;
    for (const el of document.querySelectorAll('div, span, section, footer')) {
        const text = String(el.innerText || '').trim();
        if (text && text.length < 240 && finalRe.test(text)) { footer = el; break; }
    }
    for (let el = footer; el && report.footerChain.length < 10; el = el.parentElement) report.footerChain.push(describe(el));

    // A compact copy of the answer block, ready to be saved as a test fixture:
    // no scripts, styles or external references, only the markup that the
    // selectors have to find.
    const answerBlock = document.querySelector('[data-subtree="aimc"]') || document.querySelector('[data-subtree="aimfl"]');
    let answerHtml = '';
    if (answerBlock && typeof answerBlock.cloneNode === 'function') {
        const clone = answerBlock.cloneNode(true);
        for (const node of clone.querySelectorAll('script, style, link, img, svg, video, audio, iframe')) node.remove();
        for (const node of clone.querySelectorAll('[src], [href], [srcset], [ping]')) {
            node.removeAttribute('src');
            node.removeAttribute('href');
            node.removeAttribute('srcset');
            node.removeAttribute('ping');
        }
        answerHtml = String(clone.outerHTML || '').slice(0, 12000);
    }
    report.answerHtml = answerHtml;
    return report;
})()`;

module.exports = {
    CdpBrowser,
    SNAPSHOT_SCRIPT,
    ANSWER_DOM_SCRIPT,
    clickExpression,
    typeExpression,
    resolveExpression,
    UPLOAD_DIR,
};
