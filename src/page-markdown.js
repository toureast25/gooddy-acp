// Serializes one Google AI Mode answer block into Markdown inside the page.
//
// The answer DOM is a soup of div/span elements, so the only reliable way to
// tell a paragraph from an inline run is the computed display value. That is
// why this code runs in the browser instead of parsing outerHTML in Node.
//
// The source is embedded into SNAPSHOT_SCRIPT, so it must stay a plain
// function declaration without backticks or template literals.

const MARKDOWN_SOURCE = String.raw`function gooddyMarkdownOf(root) {
    const FENCE = String.fromCharCode(96, 96, 96);
    const SKIP = { SCRIPT: 1, STYLE: 1, NOSCRIPT: 1, SVG: 1, BUTTON: 1, TEXTAREA: 1, SELECT: 1, INPUT: 1, TEMPLATE: 1, CANVAS: 1, VIDEO: 1, AUDIO: 1 };
    const BLOCK_DISPLAY = /^(block|flow-root|list-item|flex|grid|table|table-row|table-cell|table-caption|table-row-group|table-header-group)$/;
    const displayOf = (el) => {
        try { return String(getComputedStyle(el).display || ''); } catch (error) { return ''; }
    };
    const hidden = (el) => {
        if (!el || el.nodeType !== 1) return false;
        if (el.hidden || el.getAttribute('aria-hidden') === 'true') return true;
        const display = displayOf(el);
        return display === 'none';
    };
    const isBlock = (el) => BLOCK_DISPLAY.test(displayOf(el));
    const roleOf = (el) => String(el.getAttribute('role') || '').toLowerCase();
    const clean = (value) => String(value || '').replace(/[ \t\u00a0]+/g, ' ').replace(/\s+\n/g, '\n').trim();
    const oneLine = (value) => clean(value).replace(/\s*\n\s*/g, ' ');

    const imageText = (el) => {
        const alt = clean(el.getAttribute('alt') || '');
        const src = String(el.getAttribute('src') || el.currentSrc || '');
        const width = Number(el.naturalWidth || el.width || 0);
        const height = Number(el.naturalHeight || el.height || 0);
        if (width && height && width <= 40 && height <= 40) return '';
        // A data: picture is sent to Coddy as an image content block, so its
        // alt text must not leak into the answer text as a stray line.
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
        if (role === 'button' || role === 'dialog' || role === 'toolbar' || role === 'tablist' || role === 'tab') return '';
        if (tag === 'HR') return '---';
        if (tag === 'PRE') {
            const code = String(el.innerText || el.textContent || '').replace(/\n+$/, '');
            if (!code.trim()) return '';
            return FENCE + toolFence(code) + '\n' + code + '\n' + FENCE;
        }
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
        if (roleOf(el) === 'button') return '';
        if (tag === 'BR') return '\n';
        if (tag === 'IMG') return imageText(el);
        if (tag === 'CODE') {
            const text = oneLine(el.textContent);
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

    const renderChildren = (el, depth) => {
        const parts = [];
        let inline = '';
        const flush = () => {
            const text = inline.replace(/[ \t]+\n/g, '\n').replace(/^\n+|\n+$/g, '');
            if (text.trim()) parts.push(text);
            inline = '';
        };
        for (const child of el.childNodes) {
            if (child.nodeType === 3) {
                inline += String(child.nodeValue || '').replace(/[ \t\r\n\u00a0]+/g, ' ');
                continue;
            }
            if (child.nodeType !== 1) continue;
            if (SKIP[child.tagName] || hidden(child)) continue;
            if (isBlock(child) && child.tagName !== 'IMG') {
                flush();
                const block = renderBlock(child, depth);
                if (block) parts.push(block);
                continue;
            }
            inline += renderInline(child, depth);
        }
        flush();
        return parts.join('\n\n');
    };

    return renderChildren(root, 0).replace(/\n{3,}/g, '\n\n').trim();
}`;

// Pictures Google generated for the answer. They live in the page as
// data:image/...;base64 URIs, so the bytes can be taken from the snapshot and
// forwarded to Coddy as image content blocks. Icons, hidden images and the
// same picture twice are skipped; the caps keep one snapshot small.
const IMAGES_SOURCE = String.raw`function gooddyImagesOf(root) {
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
            out.push({
                mimeType: 'image/png',
                data: match[1],
                alt: String(el.getAttribute('aria-label') || '').slice(0, 200),
                width,
                height,
            });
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
            data,
            alt: String(el.alt || '').slice(0, 200),
            width,
            height,
        });
    }
    // Some Google layouts paint the generated picture into a canvas instead of
    // an <img>. Reading the pixels is expensive, so it is only done when no
    // image element carried the answer.
    if (!out.length) collectCanvas();
    return out;
}`;

module.exports = { MARKDOWN_SOURCE, IMAGES_SOURCE };
