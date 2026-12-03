const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const path = require('path');
const { createSelectors, compilePattern } = require('../src/google-selectors');

// `test/fixtures/google-aimode.html` is the answer block of a real Google AI
// Mode page, captured with `node bin\gooddy-acp.js inspect --save` (the default
// question asks for the single word OK). The selectors in src/google-selectors.js
// must keep finding the answer in it: when Google changes the markup, refresh
// the fixture with that command and let this test say what broke.
const FIXTURE = path.join(__dirname, 'fixtures', 'google-aimode.html');
const VOID_ELEMENTS = new Set(['area', 'base', 'br', 'col', 'embed', 'hr', 'img', 'input', 'link', 'meta', 'param', 'source', 'track', 'wbr']);

function decodeEntities(value) {
    return String(value)
        .replace(/&lt;/g, '<')
        .replace(/&gt;/g, '>')
        .replace(/&quot;/g, '"')
        .replace(/&#39;/g, "'")
        .replace(/&nbsp;/g, ' ')
        .replace(/&amp;/g, '&');
}

// A small tree builder: the fixture is a fragment of Google markup, and the
// test only needs tags, attributes and text to evaluate the selectors.
function parseHtml(html) {
    const root = { tag: '#root', attrs: {}, children: [] };
    const stack = [root];
    const source = String(html).replace(/<!--[\s\S]*?-->/g, '').replace(/<!doctype[^>]*>/gi, '');
    const tokens = /<(\/?)([a-zA-Z][a-zA-Z0-9-]*)((?:\s+[^\s=/>]+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+))?)*)\s*(\/?)>|([^<]+)/g;
    let token;
    while ((token = tokens.exec(source))) {
        const [, closing, tag, rawAttrs, selfClosing, text] = token;
        if (text !== undefined) {
            const value = decodeEntities(text);
            if (value.trim()) stack[stack.length - 1].children.push({ text: value });
            continue;
        }
        const name = tag.toLowerCase();
        if (closing) {
            for (let index = stack.length - 1; index > 0; index--) {
                if (stack[index].tag === name) {
                    stack.length = index;
                    break;
                }
            }
            continue;
        }
        const attrs = {};
        const attributes = /([^\s=/>]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+)))?/g;
        let attribute;
        while ((attribute = attributes.exec(rawAttrs || ''))) {
            attrs[attribute[1].toLowerCase()] = decodeEntities(attribute[2] ?? attribute[3] ?? attribute[4] ?? '');
        }
        const node = { tag: name, attrs, children: [] };
        stack[stack.length - 1].children.push(node);
        if (!selfClosing && !VOID_ELEMENTS.has(name)) stack.push(node);
    }
    return root;
}

function textOf(node) {
    if (node.text !== undefined) return node.text;
    return (node.children || []).map(textOf).join(' ');
}

function matchesSimple(node, selector) {
    const parsed = /^([a-zA-Z][a-zA-Z0-9-]*)?(?:\[([a-zA-Z0-9_-]+)(?:="([^"]*)")?\])?$/.exec(selector.trim());
    if (!parsed) return false;
    const [, tag, attribute, value] = parsed;
    if (!tag && !attribute) return false;
    if (tag && node.tag !== tag.toLowerCase()) return false;
    if (attribute) {
        const actual = node.attrs?.[attribute.toLowerCase()];
        if (actual === undefined) return false;
        if (value !== undefined && actual !== value) return false;
    }
    return true;
}

function findAll(root, selector) {
    const found = [];
    const visit = (node) => {
        if (node.tag && node.tag !== '#root'
            && String(selector).split(',').some((part) => matchesSimple(node, part))) {
            found.push(node);
        }
        for (const child of node.children || []) visit(child);
    };
    visit(root);
    return found;
}

const selectors = createSelectors();
const html = fs.readFileSync(FIXTURE, 'utf8');
const page = parseHtml(html);
const squashed = (value) => String(value).replace(/\s+/g, ' ').trim();

test('the fixture keeps the real answer markup', () => {
    assert.ok(fs.statSync(FIXTURE).size > 500, 'the fixture looks empty; regenerate it with: node bin\\gooddy-acp.js inspect --save');
    const subtrees = findAll(page, '[data-subtree]').map((node) => node.attrs['data-subtree']).sort();
    assert.deepEqual(subtrees, ['aimc', 'aimfl']);
    const block = findAll(page, '[data-subtree="aimc"]')[0];
    assert.ok(block, 'the outer answer block [data-subtree="aimc"] is gone');
    assert.equal(block.attrs['data-complete'], 'true');
});

test('the configured primary selectors find the answer in the real markup', () => {
    const headings = findAll(page, selectors.primary.heading);
    assert.equal(headings.length, 1, 'primary heading ' + selectors.primary.heading + ' no longer matches the page');
    assert.match(squashed(textOf(headings[0])), compilePattern(selectors.patterns.responseHeading));
    assert.equal(
        headings[0].attrs[selectors.primary.completeAttribute],
        selectors.primary.completeValue,
        'the heading lost ' + selectors.primary.completeAttribute + '="' + selectors.primary.completeValue + '"',
    );

    const containers = findAll(page, selectors.primary.container);
    assert.equal(containers.length, 1, 'primary container ' + selectors.primary.container + ' no longer matches the page');
    // Google answers the default question with "OK" or "ok" depending on the
    // day, so the contract is about the place of the answer, not its case.
    assert.equal(squashed(textOf(containers[0])).toLowerCase(), 'ok', 'the answer text is not inside ' + selectors.primary.container);
});

test('the semantic fallback selectors still see the heading', () => {
    const headings = selectors.semantic.headings
        .flatMap((selector) => findAll(page, selector))
        .filter((node) => compilePattern(selectors.patterns.responseHeading).test(squashed(textOf(node))));
    assert.ok(headings.length >= 1, 'no heading matches the response heading pattern any more');
});
