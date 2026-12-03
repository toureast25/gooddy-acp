const { DEFAULT_PROMPTS } = require('./prompts');

const CODDY_COMPACTION_INSTRUCTION = DEFAULT_PROMPTS.compactionInstruction;

function estimateTokens(text) {
    return Math.ceil(String(text || '').length / 2);
}

function shouldCompact(session, nextText, config) {
    // A zero or empty context window means "no known budget": automatic
    // compaction is switched off instead of compacting on every turn.
    if (!(Number(config.contextWindowTokens) > 0)) return false;
    if (!config.compactEnabled || !config.compactAuto || !session.contextTokens || !session.tabId) return false;
    const threshold = Math.floor(config.contextWindowTokens * config.compactThresholdPercent / 100);
    return session.contextTokens + estimateTokens(nextText) >= threshold;
}

function compactionPrompt(prompts = DEFAULT_PROMPTS) {
    return [
        prompts.compactionIntro,
        '',
        '<coddy-compaction-instruction>',
        prompts.compactionInstruction,
        '</coddy-compaction-instruction>',
    ].join('\n');
}

function handoffPrompt(summary, turns, keepRecentTurns = 2, prompts = DEFAULT_PROMPTS) {
    const keep = Number.isInteger(keepRecentTurns) && keepRecentTurns >= 0 ? keepRecentTurns : 2;
    const parts = [
        prompts.handoffIntro,
        '',
        prompts.handoffContextTitle,
        String(summary || '').trim(),
    ];
    const recent = keep > 0 ? turns.slice(-keep) : [];
    if (recent.length) {
        parts.push('', prompts.handoffRecentTitle);
        for (const turn of recent) {
            parts.push('', 'User:', turn.user, '', 'Assistant:', turn.assistant);
        }
    }
    return parts.join('\n');
}

module.exports = {
    CODDY_COMPACTION_INSTRUCTION,
    estimateTokens,
    shouldCompact,
    compactionPrompt,
    handoffPrompt,
};
