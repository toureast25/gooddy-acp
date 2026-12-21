package aimode

// The page scripts below are the Go counterpart of the snapshot and action
// helpers in src/google-ai-mode.js: find the AI Mode composer, recognise the
// send and stop controls, and read the latest structured answer. They are plain
// expressions so Runtime.evaluate can return their result by value.

const inputPicker = `
  const __visible = (el) => {
    if (!el) return false;
    const rect = el.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return false;
    const style = getComputedStyle(el);
    return style.display !== 'none' && style.visibility !== 'hidden' && style.opacity !== '0';
  };
  const __area = (el) => {
    const rect = el.getBoundingClientRect();
    return Math.max(0, rect.width) * Math.max(0, rect.height);
  };
  const __nameOf = (el) => (el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.getAttribute('title') || el.innerText || '').trim();
  const __inputs = Array.from(document.querySelectorAll('textarea, input, [contenteditable="true"], [role="textbox"], [role="searchbox"]')).filter((el) => {
    if (!__visible(el) || el.disabled) return false;
    if (el.tagName === 'INPUT') {
      const type = (el.getAttribute('type') || '').toLowerCase();
      if (type && ['text', 'search', 'url', 'email', 'tel'].indexOf(type) < 0) return false;
    }
    return true;
  });
  const __named = __inputs.filter((el) => /спросите что-нибудь|ask (?:ai|a question|anything)|what do you want to ask|поиск|search/i.test(__nameOf(el)));
  const __pool = __named.length ? __named : __inputs;
  __pool.sort((left, right) => __area(right) - __area(left));
  const __input = __pool[0] || null;
`

const sendPicker = `
  const __visible = (el) => {
    if (!el) return false;
    const rect = el.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return false;
    const style = getComputedStyle(el);
    return style.display !== 'none' && style.visibility !== 'hidden' && style.opacity !== '0';
  };
  const __area = (el) => {
    const rect = el.getBoundingClientRect();
    return Math.max(0, rect.width) * Math.max(0, rect.height);
  };
  const __nameOf = (el) => (el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.getAttribute('title') || el.innerText || '').trim();
  const __buttons = Array.from(document.querySelectorAll('button, [role="button"]'));
  const __send = __buttons.filter((el) => __visible(el) && !el.disabled && /^(?:отправить|спросить|send|submit|ask)$/i.test(__nameOf(el))).sort((left, right) => __area(right) - __area(left))[0] || null;
`

// markdownSource is the page-side serializer of one answer block. It mirrors
// gooddyMarkdownOf in src/page-markdown.js: the answer DOM is a soup of
// div/span elements, so the computed display value is the only reliable way to
// tell a paragraph from an inline run. The source is embedded into
// snapshotScript and must stay a plain function declaration without backticks
// or template literals.
const markdownSource = `function gooddyMarkdownOf(root) {
    const FENCE = String.fromCharCode(96, 96, 96);
    // A code block reaches the DOM twice in some layouts (a visible copy and an
    // accessible one), and both must not become two fences.
    const seenCode = {};
    const SKIP = { SCRIPT: 1, STYLE: 1, NOSCRIPT: 1, SVG: 1, BUTTON: 1, TEXTAREA: 1, SELECT: 1, INPUT: 1, TEMPLATE: 1, CANVAS: 1, VIDEO: 1, AUDIO: 1 };
    const BLOCK_DISPLAY = /^(block|flow-root|list-item|flex|grid|table|table-row|table-cell|table-caption|table-row-group|table-header-group)$/;
    const displayOf = (el) => {
        try { return String(getComputedStyle(el).display || ''); } catch (error) { return ''; }
    };
    const styleOf = (el) => {
        try { return getComputedStyle(el); } catch (error) { return null; }
    };
    const kidsOf = (el) => {
        if (el.shadowRoot && el.shadowRoot.childNodes && el.shadowRoot.childNodes.length) return el.shadowRoot.childNodes;
        return el.childNodes;
    };
    // Code and tables are content even when Google wraps them in a decorative
    // aria-hidden copy, so aria-hidden is the one hiding rule they override.
    const hasCode = (el) => {
        if (!el || el.nodeType !== 1) return false;
        const inside = (scope) => {
            try { return Boolean(scope.querySelector && scope.querySelector('pre, code, table')); } catch (error) { return false; }
        };
        return inside(el) || Boolean(el.shadowRoot && inside(el.shadowRoot));
    };
    const hidden = (el) => {
        if (!el || el.nodeType !== 1) return false;
        if (el.hidden) return true;
        const style = styleOf(el);
        if (style) {
            if (String(style.display || '') === 'none') return true;
            if (String(style.visibility || '') === 'hidden') return true;
        }
        if (el.getAttribute('aria-hidden') === 'true') return !hasCode(el);
        return false;
    };
    // A display:contents wrapper paints nothing, so it is a paragraph boundary
    // but never a block of its own.
    const isBlock = (el) => {
        const display = displayOf(el);
        return display === 'contents' || BLOCK_DISPLAY.test(display);
    };
    const roleOf = (el) => String(el.getAttribute('role') || '').toLowerCase();
    const clean = (value) => String(value || '').replace(/[ \t\u00a0]+/g, ' ').replace(/\s+\n/g, '\n').trim();
    const oneLine = (value) => clean(value).replace(/\s*\n\s*/g, ' ');

    const imageText = (el) => {
        const alt = clean(el.getAttribute('alt') || '');
        const src = String(el.getAttribute('src') || el.currentSrc || '');
        const width = Number(el.naturalWidth || el.width || 0);
        const height = Number(el.naturalHeight || el.height || 0);
        if (width && height && width <= 40 && height <= 40) return '';
        if (/^https?:/i.test(src)) return '![' + alt + '](' + src + ')';
        return '';
    };

    const toolFence = (code) => {
        const text = String(code || '').trim();
        if (!/^[\[{]/.test(text)) return '';
        try {
            const payload = JSON.parse(text);
            const items = Array.isArray(payload) ? payload : [payload];
            const looksLikeTool = items.some((item) => item && typeof item === 'object' && (typeof item.tool === 'string' || typeof item.name === 'string'));
            return looksLikeTool ? 'gooddy-tools' : 'json';
        } catch (error) {
            return '';
        }
    };

    const textOf = (el) => String(el.innerText || el.textContent || '').replace(/\n+$/, '');
    const whiteSpaceOf = (el) => {
        const style = styleOf(el);
        return style ? String(style.whiteSpace || '') : '';
    };
    const languageOf = (el) => {
        const pattern = /language-([A-Za-z0-9+#._-]+)/i;
        const code = el.tagName === 'CODE' ? el : (el.querySelector ? el.querySelector('code') : null);
        const holder = el.querySelector ? el.querySelector('[class*="language" i]') : null;
        const sources = [el, code, holder];
        for (const source of sources) {
            if (!source || !source.getAttribute) continue;
            const match = pattern.exec(String(source.getAttribute('class') || ''));
            if (match) return match[1].toLowerCase();
        }
        // Google prints the language as a short label next to the block ("bsl").
        if (!el.children) return '';
        for (const child of el.children) {
            if (child.querySelector && child.querySelector('pre, code')) continue;
            const label = String(child.innerText || child.textContent || '').trim();
            if (label && label.length <= 20 && /^[A-Za-z0-9+#._-]+$/.test(label)) return label.toLowerCase();
        }
        return '';
    };
    // codeBlockOf recognises a block of code in every shape Google has used: a
    // <pre>, a multi-line <code>, and a container marked as code that draws the
    // lines with white-space instead of a <pre>.
    const codeBlockOf = (el) => {
        const tag = el.tagName;
        if (tag === 'PRE') return { text: textOf(el), lang: languageOf(el) };
        if (tag === 'CODE') {
            const text = textOf(el);
            return text.indexOf('\n') >= 0 ? { text: text, lang: languageOf(el) } : null;
        }
        const className = String(el.getAttribute('class') || '');
        const codeLike = /(?:^|[-_])(?:code|codeblock|highlight|syntax)(?:[-_]|$)/i.test(className);
        // Google draws the second half of a long listing in a container that
        // keeps its line breaks with white-space instead of a <pre>. Recognising
        // only "pre" collapsed that half into one line.
        const preformatted = /^(?:pre|pre-wrap|break-spaces)$/.test(whiteSpaceOf(el));
        if (!codeLike && !preformatted) return null;
        const pre = el.querySelector ? el.querySelector('pre') : null;
        if (pre) return { text: textOf(pre), lang: languageOf(el) || languageOf(pre) };
        const code = el.querySelector ? el.querySelector('code') : null;
        if (code && textOf(code)) return { text: textOf(code), lang: languageOf(el) || languageOf(code) };
        const text = textOf(el);
        if (!text) return null;
        if (!codeLike && text.indexOf('\n') < 0) return null;
        return { text: text, lang: languageOf(el) };
    };
    // labelOf reads Google's language label ("bsl") printed next to a code
    // block. It is chrome, so it becomes the fence language instead of a line.
    const labelOf = (el) => {
        if (!el || el.nodeType !== 1) return '';
        const text = String(el.innerText || el.textContent || '').trim();
        if (!text || text.length > 20 || !/^[A-Za-z0-9+#._-]+$/.test(text)) return '';
        return text.toLowerCase();
    };
    const isCodeElement = (el) => {
        if (!el || el.nodeType !== 1) return false;
        if (el.tagName === 'PRE') return true;
        return Boolean(codeBlockOf(el));
    };
    const renderCode = (el, langHint) => {
        const block = codeBlockOf(el);
        if (!block) return '';
        let code = String(block.text || '');
        let lang = String(block.lang || langHint || '');
        const lines = code.split('\n');
        // The language label is page chrome, not the first line of the code.
        if (lang && lines.length > 1 && lines[0].trim().toLowerCase() === lang) {
            lines.shift();
            code = lines.join('\n');
        }
        if (!code.trim()) return '';
        if (!lang) lang = toolFence(code);
        const key = code.trim();
        if (seenCode[key]) return '';
        seenCode[key] = true;
        return FENCE + lang + '\n' + code.replace(/\n+$/, '') + '\n' + FENCE;
    };

    const renderTable = (el) => {
        const rows = Array.from(el.querySelectorAll('tr')).filter((row) => !hidden(row));
        if (!rows.length) return '';
        const cellsOf = (row) => Array.from(row.children)
            .filter((cell) => /^(TD|TH)$/.test(cell.tagName))
            .map((cell) => oneLine(renderChildren(cell, 0)).replace(/\|/g, '\\|'));
        const header = cellsOf(rows[0]);
        if (!header.length) return '';
        const lines = ['| ' + header.join(' | ') + ' |', '| ' + header.map(() => '---').join(' | ') + ' |'];
        for (const row of rows.slice(1)) {
            const cells = cellsOf(row);
            if (cells.length) lines.push('| ' + cells.join(' | ') + ' |');
        }
        return lines.join('\n');
    };

    const renderList = (el, depth) => {
        const ordered = el.tagName === 'OL';
        const items = Array.from(el.children).filter((child) => child.tagName === 'LI' || roleOf(child) === 'listitem');
        const pad = '   '.repeat(depth);
        const lines = [];
        let index = Number(el.getAttribute('start') || 1);
        for (const item of items) {
            if (hidden(item)) continue;
            const body = renderChildren(item, depth + 1);
            if (!body) continue;
            const marker = ordered ? (index++) + '. ' : '- ';
            const bodyLines = body.split('\n');
            lines.push(pad + marker + bodyLines[0]);
            for (const line of bodyLines.slice(1)) lines.push(line ? pad + '   ' + line : '');
        }
        return lines.join('\n');
    };

    const renderHeading = (el, depth) => {
        const tag = el.tagName;
        let level = /^H[1-6]$/.test(tag) ? Number(tag.slice(1)) : Number(el.getAttribute('aria-level') || 0);
        if (!level || level < 1 || level > 6) level = 3;
        const text = oneLine(renderChildren(el, depth));
        return text ? '#'.repeat(level) + ' ' + text : '';
    };

    const renderBlock = (el, depth) => {
        const tag = el.tagName;
        const role = roleOf(el);
        if (SKIP[tag] || hidden(el)) return '';
        // A button-like wrapper is page chrome, but Google also makes the whole
        // code block clickable, so its content still has to be read.
        if (role === 'button' || role === 'dialog' || role === 'toolbar' || role === 'tablist' || role === 'tab') {
            if (!hasCode(el)) return '';
        }
        if (tag === 'HR') return '---';
        const code = renderCode(el);
        if (code) return code;
        if (tag === 'PRE') return '';
        if (tag === 'TABLE') return renderTable(el);
        if (tag === 'UL' || tag === 'OL' || role === 'list') return renderList(el, depth);
        if (/^H[1-6]$/.test(tag) || role === 'heading') return renderHeading(el, depth);
        if (tag === 'BLOCKQUOTE') {
            const body = renderChildren(el, depth);
            return body ? body.split('\n').map((line) => (line ? '> ' + line : '>')).join('\n') : '';
        }
        return renderChildren(el, depth);
    };

    const renderInline = (el, depth) => {
        const tag = el.tagName;
        if (SKIP[tag] || hidden(el)) return '';
        if (roleOf(el) === 'button' && !hasCode(el)) return '';
        if (tag === 'BR') return '\n';
        if (tag === 'IMG') return imageText(el);
        if (tag === 'CODE') {
            const text = oneLine(el.textContent);
            const block = renderCode(el);
            if (block) return block;
            const tick = String.fromCharCode(96);
            return text ? tick + text + tick : '';
        }
        if (tag === 'A') {
            const text = oneLine(renderChildren(el, depth));
            const href = String(el.href || el.getAttribute('href') || '');
            return text && /^https?:/i.test(href) ? '[' + text + '](' + href + ')' : text;
        }
        const inner = renderChildren(el, depth);
        if (tag === 'B' || tag === 'STRONG') return inner ? '**' + inner + '**' : '';
        if (tag === 'I' || tag === 'EM') return inner ? '*' + inner + '*' : '';
        return inner;
    };

    // Google prints its code panel note as a block of its own under every
    // listing. It is page chrome: left in the answer it landed between the two
    // halves of one block and split it in two.
    const captionOf = (el) => {
        if (!el || el.nodeType !== 1) return false;
        const text = String(el.innerText || el.textContent || '').trim().toLowerCase().replace(/\.$/, '');
        return text === 'используйте код с осторожностью' || text === 'use code with caution';
    };

    const renderChildren = (el, depth) => {
        const parts = [];
        let inline = '';
        let previous = null;
        // A container that keeps its line breaks with white-space (pre-wrap,
        // break-spaces) must not have its text node collapsed: newlines and
        // indentation are the code itself.
        const preformatted = /^(?:pre|pre-wrap|break-spaces)$/.test(whiteSpaceOf(el));
        const flush = () => {
            const text = inline.replace(/[ \t]+\n/g, '\n').replace(/^\n+|\n+$/g, '');
            if (text.trim()) parts.push(text);
            inline = '';
        };
        for (const child of kidsOf(el)) {
            if (child.nodeType === 3) {
                inline += preformatted
                    ? String(child.nodeValue || '').replace(/\u00a0/g, ' ')
                    : String(child.nodeValue || '').replace(/[ \t\r\n\u00a0]+/g, ' ');
                continue;
            }
            if (child.nodeType !== 1) continue;
            if (SKIP[child.tagName] || hidden(child) || captionOf(child)) continue;
            if (isBlock(child) && child.tagName !== 'IMG') {
                flush();
                // The language label is a block of its own before the code, so it
                // is taken from the previous sibling and removed from the text.
                const hint = isCodeElement(child) ? labelOf(previous) : '';
                const block = hint ? (renderCode(child, hint) || renderBlock(child, depth)) : renderBlock(child, depth);
                if (block && hint && parts.length && oneLine(parts[parts.length - 1]) === hint) parts.pop();
                if (block) parts.push(block);
                previous = child;
                continue;
            }
            inline += renderInline(child, depth);
            previous = child;
        }
        flush();
        return parts.join('\n\n');
    };

    // Google prints the language of a code block as a short paragraph right
    // before it ("bsl"). That paragraph is chrome: it becomes the fence language
    // and disappears from the answer text.
    const attachLanguageLabels = (markdown) => {
        const lines = markdown.split('\n');
        const out = [];
        let open = false;
        for (const line of lines) {
            const trimmed = line.trim();
            if (trimmed.indexOf(FENCE) === 0) {
                if (open) {
                    open = false;
                    out.push(line);
                    continue;
                }
                open = true;
                if (trimmed === FENCE) {
                    let cursor = out.length - 1;
                    while (cursor >= 0 && !out[cursor].trim()) cursor--;
                    const candidate = cursor >= 0 ? out[cursor].trim() : '';
                    if (candidate && candidate.length <= 20 && /^[A-Za-z0-9+#._-]+$/.test(candidate)) {
                        out.splice(cursor, 1);
                        while (out.length && !out[out.length - 1].trim()) out.pop();
                        out.push(FENCE + candidate.toLowerCase());
                        continue;
                    }
                }
                out.push(line);
                continue;
            }
            out.push(line);
        }
        return out.join('\n');
    };

    return attachLanguageLabels(renderChildren(root, 0).replace(/\n{3,}/g, '\n\n').trim());
}`

// imagesSource walks the answer block for pictures Google generated. The Go
// provider had no counterpart of gooddyImagesOf from src/page-markdown.js, so a
// drawn picture was lost while the text still mentioned it.
const imagesSource = `function gooddyImagesOf(root) {
    const MAX_IMAGES = 4;
    const MAX_BASE64 = 12 * 1024 * 1024;
    const out = [];
    const seen = {};
    if (!root) return out;
    const collectCanvas = () => {
        for (const el of root.querySelectorAll('canvas')) {
            if (out.length >= MAX_IMAGES) break;
            if (el.hidden || el.getAttribute('aria-hidden') === 'true') continue;
            const width = Number(el.width || 0);
            const height = Number(el.height || 0);
            if (width && height && (width <= 40 || height <= 40 || width > 4096 || height > 4096)) continue;
            let encoded = '';
            try { encoded = String(el.toDataURL('image/png')); } catch (error) { continue; }
            const match = /^data:image\/png;base64,([A-Za-z0-9+/=]+)$/.exec(encoded);
            if (!match || seen[match[1]] || match[1].length > MAX_BASE64) continue;
            seen[match[1]] = true;
            out.push({ mimeType: 'image/png', data: match[1], alt: String(el.getAttribute('aria-label') || '').slice(0, 200), width: width, height: height });
        }
    };
    for (const el of root.querySelectorAll('img')) {
        if (out.length >= MAX_IMAGES) break;
        if (el.hidden || el.getAttribute('aria-hidden') === 'true') continue;
        const src = String(el.currentSrc || el.src || '');
        const match = /^data:(image\/(?:png|jpeg|jpg|gif|webp));base64,([A-Za-z0-9+/=]+)$/i.exec(src);
        if (!match) continue;
        const data = match[2];
        if (!data || data.length > MAX_BASE64 || seen[data]) continue;
        const width = Number(el.naturalWidth || el.width || 0);
        const height = Number(el.naturalHeight || el.height || 0);
        if (width && height && width <= 40 && height <= 40) continue;
        seen[data] = true;
        out.push({
            mimeType: match[1].toLowerCase() === 'image/jpg' ? 'image/jpeg' : match[1].toLowerCase(),
            data: data,
            alt: String(el.alt || '').slice(0, 200),
            width: width,
            height: height
        });
    }
    if (!out.length) collectCanvas();
    return out;
}`

// answerRootPicker resolves the heading of the latest answer, the container it
// sits in and the answer block around it. The snapshot and the inspection
// scripts share it so a diagnostic report describes the nodes the provider
// actually reads.
const answerRootPicker = `
  const __heads = Array.from(document.querySelectorAll('h3[data-ignore-copy]'));
  const __head = __heads.length ? __heads[__heads.length - 1] : null;
  const __parent = __head && __head.parentElement ? __head.parentElement : null;
  const __aimc = __head && typeof __head.closest === 'function' ? __head.closest('[data-subtree="aimc"]') : null;
`

const snapshotScript = `(() => {` + markdownSource + imagesSource + `
  const visible = (el) => {
    if (!el) return false;
    const rect = el.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return false;
    const style = getComputedStyle(el);
    return style.display !== 'none' && style.visibility !== 'hidden' && style.opacity !== '0';
  };
  const area = (el) => {
    const rect = el.getBoundingClientRect();
    return Math.max(0, rect.width) * Math.max(0, rect.height);
  };
  const nameOf = (el) => (el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.getAttribute('title') || el.innerText || '').trim();
  const text = document.body ? document.body.innerText : '';
  const buttons = Array.from(document.querySelectorAll('button, [role="button"]'));
  const inputs = Array.from(document.querySelectorAll('textarea, input, [contenteditable="true"], [role="textbox"], [role="searchbox"]')).filter((el) => {
    if (!visible(el) || el.disabled) return false;
    if (el.tagName === 'INPUT') {
      const type = (el.getAttribute('type') || '').toLowerCase();
      if (type && ['text', 'search', 'url', 'email', 'tel'].indexOf(type) < 0) return false;
    }
    return true;
  });
  const named = inputs.filter((el) => /спросите что-нибудь|ask (?:ai|a question|anything)|what do you want to ask|поиск|search/i.test(nameOf(el)));
  const pool = named.length ? named : inputs;
  pool.sort((left, right) => area(right) - area(left));
  const input = pool[0] || null;
  const send = buttons.filter((el) => visible(el) && !el.disabled && /^(?:отправить|спросить|send|submit|ask)$/i.test(nameOf(el))).sort((left, right) => area(right) - area(left))[0] || null;
  const generating = buttons.some((el) => visible(el) && /остановить|stop generating|stop response|прекратить/i.test(nameOf(el)));
  // The composer is the closest ancestor of the input that holds its Send
  // button. Anything wider also holds the sidebar of earlier threads, whose
  // buttons carry the very same file names and were counted as attachments.
  // Use the button we already selected as visible: the first matching button in
  // document order can belong to an old turn and never be inside the composer.
  const sendAnchor = send || buttons.find((el) => visible(el) && /^(?:отправить|спросить|send|submit|ask)$/i.test(nameOf(el)));
  let composer = input;
  if (sendAnchor) {
    while (composer && !composer.contains(sendAnchor)) composer = composer.parentElement;
  }
  const shown = (el) => {
    if (!el) return false;
    const s = getComputedStyle(el);
    return s.display !== 'none' && s.visibility !== 'hidden' && s.opacity !== '0';
  };
  const chipName = /\.(?:json|md|txt|csv|log|png|jpe?g|gif|webp|pdf|docx?|xlsx?)$/i;
  const chipNodes = composer
    ? Array.from(composer.querySelectorAll('*')).filter((el) => shown(el) && chipName.test((el.innerText || '').trim()))
    : [];
  // A rendered chip has several wrappers with the same text; its tooltip leaf
  // itself may have a zero-sized box. Counting only innermost shown nodes gives
  // one chip per file whatever markup Google uses for the wrapper.
  const chips = chipNodes.filter((el) => !chipNodes.some((other) => other !== el && el.contains(other))).length;
  const uploading = composer
    ? Array.from(composer.querySelectorAll('[role="progressbar"], [aria-busy="true"]')).some(visible)
    : false;
  const signIn = buttons.some((el) => visible(el) && /^(?:войти|sign in)$/i.test(nameOf(el)))
    || /(?:вы не вошли в аккаунт|you(?:'re| are) not signed in|sign in to continue)/i.test(text);
  const heads = Array.from(document.querySelectorAll('h3[data-ignore-copy]'));
  const head = heads.length ? heads[heads.length - 1] : null;
  let heading = '';
  let answer = '';
  let markdown = '';
  let scriptError = '';
  let images = [];
  let complete = false;
  let settled = false;
  // Google prints the answer's action bar ("Скопировать текст", "Хороший
  // ответ") and the "Попробовать без персонализации" footer only once the
  // answer is whole. data-complete is no longer set on the block, so this is
  // the signal the page actually carries for a finished answer.
  const settledName = /^(?:скопировать текст|copy text|попробовать без персонализации|try without personalization)/i;
  if (head) {
    heading = (head.innerText || head.textContent || '').trim();
    // Google sometimes keeps every block of the whole dialogue under one
    // parent. Taking that parent serialized the entire conversation as the
    // answer, so the root is narrowed to the block that holds this answer only.
    const holdsOtherAnswers = (el) => Boolean(el)
      && Array.from(el.querySelectorAll('h3[data-ignore-copy]')).some((other) => other !== head);
    let root = head.parentElement;
    const answerBlock = typeof head.closest === 'function' ? head.closest('[data-subtree="aimc"]') : null;
    if (holdsOtherAnswers(root) && answerBlock && answerBlock.contains(head) && !holdsOtherAnswers(answerBlock)) {
      root = answerBlock;
    }
    complete = head.getAttribute('data-complete') === 'true'
      && !!root && root.getAttribute('data-complete') === 'true';
    const block = answerBlock;
    const scope = block || root;
    if (scope) {
      settled = Array.from(scope.querySelectorAll('button, [role="button"]')).some((el) =>
        visible(el) && Boolean(head.compareDocumentPosition(el) & 4) && settledName.test(nameOf(el).trim()));
    }
    if (root) {
      answer = Array.from(root.querySelectorAll('[data-subtree="aimfl"]'))
        .filter((el) => Boolean(head.compareDocumentPosition(el) & 4))
        .map((el) => (el.innerText || el.textContent || '').trim())
        .filter(Boolean)
        .join('\n');
      // A code block is sometimes rendered by a container next to the answer
      // text instead of inside it. Widening the root up to the answer block
      // keeps such a block from disappearing without touching the normal case.
      let used = root;
      if (block) {
        const stray = Array.from(block.querySelectorAll('pre')).filter((el) => {
          if (root.contains(el)) return false;
          const position = head.compareDocumentPosition(el);
          return Boolean(position & 4);
        });
        if (stray.length) {
          let wider = root;
          while (wider && !wider.contains(stray[0])) wider = wider.parentElement;
          if (wider && !holdsOtherAnswers(wider)) used = wider;
        }
      }
      try {
        markdown = gooddyMarkdownOf(used);
      } catch (error) {
        markdown = '';
        scriptError = String(error);
      }
      try {
        images = gooddyImagesOf(used);
      } catch (error) {
        images = [];
      }
    }
  }
  return {
    url: location.href,
    title: document.title,
    readyState: document.readyState,
    text: text,
    heading: heading,
    answer: answer,
    markdown: markdown,
    scriptError: scriptError,
    aiImages: images,
    complete: complete,
    settled: settled,
    inputFound: !!input,
    inputTag: input ? input.tagName.toLowerCase() : '',
    inputValue: input ? String(input.value !== undefined ? input.value : (input.innerText || '')) : '',
    sendFound: !!send,
    sendDisabled: send ? !!send.disabled : false,
    generating: generating,
    chips: chips,
    uploading: uploading,
    signIn: signIn
  };
})()`

// threadScript serializes every answer block of the open thread: the heading
// names the question Google recorded, the markdown is the answer body. A
// reopened Coddy chat is restored from this list.
const threadScript = `(() => {` + markdownSource + `
  const heads = Array.from(document.querySelectorAll('h3[data-ignore-copy]'));
  return heads.map((head) => {
    const root = head.parentElement;
    let markdown = '';
    try { markdown = root ? gooddyMarkdownOf(root) : ''; } catch (error) { markdown = ''; }
    return {
      heading: (head.innerText || head.textContent || '').trim(),
      markdown: markdown
    };
  });
})()`

const focusScript = `(() => {` + inputPicker + `
  if (!__input) return { found: false };
  window.__gooddyInput = __input;
  __input.click();
  __input.focus();
  if (typeof __input.setSelectionRange === 'function') {
    try { __input.setSelectionRange(__input.value.length, __input.value.length); } catch (error) {}
  }
  return {
    found: true,
    tag: __input.tagName.toLowerCase(),
    value: String(__input.value !== undefined ? __input.value : (__input.innerText || ''))
  };
})()`

const clearScript = `(() => {
  const el = window.__gooddyInput;
  if (!el) return false;
  el.focus();
  if ('value' in el) {
    const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    const setter = Object.getOwnPropertyDescriptor(proto, 'value').set;
    setter.call(el, '');
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
  } else {
    el.textContent = '';
    el.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'deleteContentBackward' }));
  }
  return true;
})()`

const clickSendScript = `(() => {` + sendPicker + `
  if (!__send) return { found: false };
  __send.click();
  return { found: true };
})()`

func setValueScript(literal string) string {
	return `(() => {
  const el = window.__gooddyInput;
  if (!el) return false;
  el.focus();
  const text = ` + literal + `;
  if ('value' in el) {
    const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    const setter = Object.getOwnPropertyDescriptor(proto, 'value').set;
    setter.call(el, text);
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
  } else {
    el.textContent = text;
    el.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertText', data: text }));
  }
  return true;
})()`
}
