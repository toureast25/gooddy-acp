const test = require('node:test');
const assert = require('node:assert/strict');
const {
    DEFAULT_SELECTORS,
    createSelectors,
    mergeSelectors,
    compilePattern,
    selectorsToScript,
} = require('../src/google-selectors');

test('default selectors contain the three extraction tiers', () => {
    assert.equal(DEFAULT_SELECTORS.primary.heading, 'h3[data-ignore-copy]');
    assert.equal(DEFAULT_SELECTORS.primary.container, '[data-subtree="aimfl"]');
    assert.deepEqual(DEFAULT_SELECTORS.semantic.headings, ['[role="heading"]', 'h2', 'h3']);
    assert.equal(DEFAULT_SELECTORS.textFallback.source, 'body.innerText');
    assert.match(DEFAULT_SELECTORS.patterns.responseHeading.source, /AI Mode response/);
});

test('createSelectors merges optional overrides from config', () => {
    const selectors = createSelectors({ google: { selectors: { primary: { heading: 'h2[data-answer]' } } } });
    assert.equal(selectors.primary.heading, 'h2[data-answer]');
    assert.equal(selectors.primary.container, '[data-subtree="aimfl"]');
});

test('createSelectors supports direct selector overrides', () => {
    const selectors = createSelectors({ selectors: { semantic: { headings: ['[role="heading"]'] } } });
    assert.deepEqual(selectors.semantic.headings, ['[role="heading"]']);
});

test('compilePattern compiles source/flags objects', () => {
    const pattern = compilePattern(DEFAULT_SELECTORS.patterns.responseHeading);
    assert.equal(pattern.test('AI Mode response is ready'), true);
    assert.equal(pattern.flags.includes('i'), true);
});

test('selectorsToScript produces an injectable GOODDY_SELECTORS definition', () => {
    const script = selectorsToScript();
    assert.match(script, /^const GOODDY_SELECTORS = /);
    assert.doesNotThrow(() => new Function(script));
    const value = new Function(script + '\nreturn GOODDY_SELECTORS;')();
    assert.equal(value.primary.heading, 'h3[data-ignore-copy]');
    assert.ok(value.meta === undefined);
});

test('mergeSelectors does not mutate its inputs', () => {
    const base = { primary: { heading: 'h3[data-ignore-copy]' } };
    const merged = mergeSelectors(base, { primary: { heading: 'h2' } });
    assert.equal(base.primary.heading, 'h3[data-ignore-copy]');
    assert.equal(merged.primary.heading, 'h2');
});
