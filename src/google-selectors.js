'use strict';

// Centralized, configurable registry of the DOM selectors, completion signals
// and locale patterns used to extract a Google AI Mode answer. Keeping them
// here means the same definitions can be compiled into the in-page snapshot
// script and reused by the Node side without duplicating regexes.

const DEFAULT_LOCALE_PATTERNS = {
    ru: {
        responseHeadings: ['Ответ в режиме ИИ', 'Ответ ИИ', 'AI Mode response'],
        aiMode: ['Режим ИИ', 'Чат в режиме ИИ', 'Ответ в режиме ИИ'],
        footer: ['ИИ может ошибаться', 'Перейти к предыдущему запросу', 'Ответ от режима ИИ готов', 'Попробовать без персонализации', 'Ваш файл', 'Доступно только вам'],
        final: ['Ответ от режима ИИ готов'],
        blocked: ['unusual traffic', 'система обнаружила необычный трафик', 'captcha', 'подтвердите, что вы не робот'],
        inputNames: ['задайте вопрос', 'о чем вы хотите спросить', 'спросите', 'поиск'],
        sendButtons: ['отправить', 'send', 'submit'],
    },
    en: {
        responseHeadings: ['AI Mode response', 'AI response'],
        aiMode: ['AI Mode', 'AI Mode chat', 'AI Mode conversation', 'AI Mode response'],
        footer: ['AI can make mistakes', 'Go to previous query', 'AI Mode response is ready', 'Try without personalization', 'Your file', 'Only you can see this'],
        final: ['AI Mode response is ready'],
        blocked: ['unusual traffic', 'captcha'],
        inputNames: ['ask ai', 'ask a question', 'ask anything', 'what do you want to ask', 'search'],
        sendButtons: ['send', 'submit'],
    },
};

const RESPONSE_HEADING_TEXTS = Array.from(new Set(
    DEFAULT_LOCALE_PATTERNS.ru.responseHeadings.concat(DEFAULT_LOCALE_PATTERNS.en.responseHeadings)
));

const FOOTER_TEXTS = Array.from(new Set(
    DEFAULT_LOCALE_PATTERNS.ru.footer.concat(DEFAULT_LOCALE_PATTERNS.en.footer)
));

const FINAL_TEXTS = Array.from(new Set(
    DEFAULT_LOCALE_PATTERNS.ru.final.concat(DEFAULT_LOCALE_PATTERNS.en.final)
));

const BLOCKED_TEXTS = Array.from(new Set(
    DEFAULT_LOCALE_PATTERNS.ru.blocked.concat(DEFAULT_LOCALE_PATTERNS.en.blocked)
));

function escapeRegex(value) {
    return String(value).replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function joinAlternation(values) {
    return values.map(escapeRegex).join('|');
}

const DEFAULT_SELECTORS = normalizeAliases({
    primary: {
        heading: 'h3[data-ignore-copy]',
        container: '[data-subtree="aimfl"]',
        completeAttribute: 'data-complete',
        completeValue: 'true',
    },
    semantic: {
        headings: ['[role="heading"]', 'h2', 'h3'],
        container: 'parent',
    },
    textFallback: {
        source: 'body.innerText',
    },
    localePatterns: DEFAULT_LOCALE_PATTERNS,
    patterns: {
        responseHeading: {
            source: '^(?:' + joinAlternation(RESPONSE_HEADING_TEXTS) + ').*$',
            flags: 'i',
        },
        footer: {
            source: '^(?:' + joinAlternation(FOOTER_TEXTS) + ').*$',
            flags: 'i',
        },
        final: {
            source: '(?:' + joinAlternation(FINAL_TEXTS) + ')',
            flags: 'i',
        },
        blocked: {
            source: '(?:' + joinAlternation(BLOCKED_TEXTS) + ')',
            flags: 'i',
        },
    },
    completionSignals: {
        attribute: 'data-complete',
        value: 'true',
        finalTexts: FINAL_TEXTS,
    },
    // Flat convenience aliases for older callers and tests.
    primaryHeadingSelector: 'h3[data-ignore-copy]',
    primaryContainerSelector: '[data-subtree="aimfl"]',
    completeAttribute: 'data-complete',
    completeValue: 'true',
    semanticHeadingSelectors: ['[role="heading"]', 'h2', 'h3'],
    responseHeadingPattern: '^(?:' + joinAlternation(RESPONSE_HEADING_TEXTS) + ').*$',
    responseHeadingFlags: 'i',
    footerPattern: '^(?:' + joinAlternation(FOOTER_TEXTS) + ').*$',
    footerFlags: 'i',
    finalPattern: '(?:' + joinAlternation(FINAL_TEXTS) + ')',
    finalFlags: 'i',
    blockedPattern: '(?:' + joinAlternation(BLOCKED_TEXTS) + ')',
    blockedFlags: 'i',
});

function clone(value) {
    if (value === null || typeof value !== 'object') return value;
    if (Array.isArray(value)) return value.map(clone);
    const out = {};
    for (const key of Object.keys(value)) out[key] = clone(value[key]);
    return out;
}

function isPlainObject(value) {
    return Boolean(value) && typeof value === 'object' && !Array.isArray(value);
}

function deepMerge(base, overrides) {
    if (!isPlainObject(base)) return clone(overrides);
    if (!isPlainObject(overrides)) return clone(base);
    const result = clone(base);
    for (const key of Object.keys(overrides)) {
        if (isPlainObject(overrides[key]) && isPlainObject(result[key])) {
            result[key] = deepMerge(result[key], overrides[key]);
        } else {
            result[key] = clone(overrides[key]);
        }
    }
    return result;
}

function extractOverrides(config) {
    if (!config) return null;
    if (isPlainObject(config.selectors)) return config.selectors;
    if (isPlainObject(config.googleSelectors)) return config.googleSelectors;
    if (isPlainObject(config.selectorOverrides)) return config.selectorOverrides;
    if (isPlainObject(config.google) && isPlainObject(config.google.selectors)) return config.google.selectors;
    if (isPlainObject(config.google) && isPlainObject(config.google.selectorOverrides)) return config.google.selectorOverrides;
    if (isPlainObject(config.selectors) === false && isPlainObject(config.overrides)) return config.overrides;
    return null;
}

function normalizeAliases(selectors) {
    const s = selectors || {};
    s.primary = s.primary || {};
    if (!s.primary.heading) s.primary.heading = s.primary.headingSelector || s.primary.selector || 'h3[data-ignore-copy]';
    s.primary.headingSelector = s.primary.headingSelector || s.primary.heading;
    s.primary.headingCss = s.primary.headingCss || s.primary.heading;
    s.primary.selector = s.primary.selector || s.primary.heading;
    if (!s.primary.container) s.primary.container = s.primary.containerSelector || s.primary.containerCss || '[data-subtree="aimfl"]';
    s.primary.containerSelector = s.primary.containerSelector || s.primary.container;
    s.primary.containerCss = s.primary.containerCss || s.primary.container;
    if (!s.primary.completeAttribute) s.primary.completeAttribute = s.primary.completeAttr || s.primary.complete || 'data-complete';
    s.primary.completeAttr = s.primary.completeAttr || s.primary.completeAttribute;
    s.primary.complete = s.primary.complete || s.primary.completeAttribute;
    if (!s.primary.completeValue) s.primary.completeValue = s.primary.completeEquals || 'true';
    s.semantic = s.semantic || {};
    if (!Array.isArray(s.semantic.headings)) s.semantic.headings = s.semantic.headingSelectors || ['[role="heading"]', 'h2', 'h3'];
    s.semantic.headingSelectors = s.semantic.headingSelectors || s.semantic.headings;
    s.textFallback = s.textFallback || {};
    if (!s.textFallback.source) s.textFallback.source = 'body.innerText';
    // Flat aliases.
    s.primaryHeadingSelector = s.primaryHeadingSelector || s.primary.heading;
    s.primaryContainerSelector = s.primaryContainerSelector || s.primary.container;
    s.completeAttribute = s.completeAttribute || s.primary.completeAttribute;
    s.completeValue = s.completeValue || s.primary.completeValue;
    s.semanticHeadingSelectors = s.semanticHeadingSelectors || s.semantic.headings;
    s.primarySelector = s.primarySelector || s.primary.heading;
    s.containerSelector = s.containerSelector || s.primary.container;
    return s;
}

function createSelectors(config) {
    const overrides = extractOverrides(config);
    const merged = deepMerge(DEFAULT_SELECTORS, overrides || {});
    // Normalize a few common shorthand overrides.
    if (overrides && typeof overrides.responseHeading === 'string') {
        merged.patterns.responseHeading = { source: overrides.responseHeading, flags: 'i' };
        merged.responseHeadingPattern = overrides.responseHeading;
    }
    return normalizeAliases(merged);
}

function mergeSelectors(base, overrides) {
    return deepMerge(base || DEFAULT_SELECTORS, overrides || {});
}

function normalizeSelectors(config) {
    return createSelectors(config);
}

function resolveSelectors(config) {
    return createSelectors(config);
}

function buildSelectors(config) {
    return createSelectors(config);
}

function getSelectors(config) {
    return createSelectors(config);
}

function selectorsFromConfig(config) {
    return createSelectors(config);
}

function fromConfig(config) {
    return createSelectors(config);
}

function toSerializable(selectors) {
    return clone(createSelectors(selectors));
}

function compilePattern(pattern, fallbackFlags = 'i') {
    if (pattern instanceof RegExp) return new RegExp(pattern.source, pattern.flags);
    if (isPlainObject(pattern) && typeof pattern.source === 'string') {
        return new RegExp(pattern.source, pattern.flags || fallbackFlags);
    }
    if (typeof pattern === 'string') {
        return new RegExp(pattern, fallbackFlags);
    }
    return new RegExp('', fallbackFlags);
}

function headingPattern(custom, selectors) {
    if (custom) {
        try {
            return new RegExp(custom, 'i');
        } catch (error) {
            throw new Error('GOODDY_RESPONSE_HEADING is not a valid regular expression');
        }
    }
    const resolved = createSelectors(selectors);
    return compilePattern(resolved.patterns.responseHeading);
}

function footerPattern(selectors) {
    const resolved = createSelectors(selectors);
    return compilePattern(resolved.patterns.footer);
}

function finalPattern(selectors) {
    const resolved = createSelectors(selectors);
    return compilePattern(resolved.patterns.final);
}

function blockedPattern(selectors) {
    const resolved = createSelectors(selectors);
    return compilePattern(resolved.patterns.blocked);
}

function selectorsToScript(selectors) {
    const resolved = createSelectors(selectors);
    const serializable = toSerializable(resolved);
    return 'const GOODDY_SELECTORS = ' + JSON.stringify(serializable) + ';';
}

function selectorsToInlineScript(selectors) {
    return selectorsToScript(selectors);
}

function inlineSelectors(selectors) {
    return selectorsToScript(selectors);
}

function toInlineScript(selectors) {
    return selectorsToScript(selectors);
}

function serializeSelectors(selectors) {
    return toSerializable(selectors);
}

function serialize(selectors) {
    return toSerializable(selectors);
}

const api = {
    DEFAULT_SELECTORS,
    DEFAULTS: DEFAULT_SELECTORS,
    SELECTORS: DEFAULT_SELECTORS,
    DEFAULT_LOCALE_PATTERNS,
    LOCALE_PATTERNS: DEFAULT_LOCALE_PATTERNS,
    localePatterns: DEFAULT_LOCALE_PATTERNS,
    locale: DEFAULT_LOCALE_PATTERNS,
    RESPONSE_HEADING_TEXTS,
    FOOTER_TEXTS,
    FINAL_TEXTS,
    BLOCKED_TEXTS,
    createSelectors,
    createSelectorRegistry: createSelectors,
    resolveSelectors,
    mergeSelectors,
    normalizeSelectors,
    buildSelectors,
    getSelectors,
    selectorsFromConfig,
    fromConfig,
    toSerializable,
    serializeSelectors,
    serialize,
    compilePattern,
    compileRegex: compilePattern,
    patternFrom: compilePattern,
    headingPattern,
    footerPattern,
    finalPattern,
    blockedPattern,
    selectorsToScript,
    selectorsToInlineScript,
    inlineSelectors,
    toInlineScript,
    clone,
};

module.exports = api;

// Named exports for callers that destructure.
for (const key of Object.keys(api)) {
    module.exports[key] = api[key];
}
