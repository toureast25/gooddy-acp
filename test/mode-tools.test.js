const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const {
    DEFAULT_MODE_TOOLS,
    ensureModeTools,
    matchesMcpTool,
    matchesTool,
    readModeConfig,
    readModeMcp,
    readModeTools,
} = require('../src/mode-tools');

function tempFile() {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-modes-'));
    return path.join(dir, 'modes.json');
}

test('mode tools default to all agent tools, read-only plan/ask plus plan and question', () => {
    assert.deepEqual(readModeTools(''), {
        agent: ['*'],
        plan: ['read', 'glob', 'grep', 'print_tree', 'plan', 'question'],
        ask: ['read', 'glob', 'grep', 'print_tree', 'question'],
    });
    assert.deepEqual(readModeTools(path.join(os.tmpdir(), 'gooddy-missing-modes.json')), {
        agent: ['*'],
        plan: ['read', 'glob', 'grep', 'print_tree', 'plan', 'question'],
        ask: ['read', 'glob', 'grep', 'print_tree', 'question'],
    });
});

test('MCP is on by default for agent and off for plan and ask', () => {
    const mcp = readModeMcp('');
    assert.deepEqual(mcp.agent, { allowed: true, patterns: ['*'] });
    assert.deepEqual(mcp.plan, { allowed: false, patterns: [] });
    assert.deepEqual(mcp.ask, { allowed: false, patterns: [] });
});

test('a modes file overrides each mode and accepts a flat object or a modes wrapper', () => {
    const file = tempFile();
    fs.writeFileSync(file, JSON.stringify({ modes: { agent: ['read'], plan: ['grep'], ask: [] } }));
    assert.deepEqual(readModeTools(file), { agent: ['read'], plan: ['grep'], ask: [] });
    assert.deepEqual(readModeMcp(file), {
        agent: { allowed: false, patterns: [] },
        plan: { allowed: false, patterns: [] },
        ask: { allowed: false, patterns: [] },
    });

    fs.writeFileSync(file, JSON.stringify({ agent: ['*'], plan: ['read', 'memory'] }));
    assert.deepEqual(readModeTools(file), {
        agent: ['*'],
        plan: ['read', 'memory'],
        ask: ['read', 'glob', 'grep', 'print_tree', 'question'],
    });
});

test('an object mode keeps native tools and MCP allowlists independent', () => {
    const file = tempFile();
    fs.writeFileSync(file, JSON.stringify({
        modes: {
            agent: {
                tools: ['read', 'grep', '1c-console__run_1c_code_ro'],
                mcp: ['1c-console__run_1c_code_ro', 'v8help__*'],
            },
            plan: { tools: ['read', 'plan'], mcp: false },
            ask: { tools: ['read'], mcp: [] },
        },
    }));
    assert.deepEqual(readModeConfig(file), {
        agent: {
            tools: ['read', 'grep', '1c-console__run_1c_code_ro'],
            mcp: { allowed: true, patterns: ['1c-console__run_1c_code_ro', 'v8help__*'] },
        },
        plan: { tools: ['read', 'plan'], mcp: { allowed: false, patterns: [] } },
        ask: { tools: ['read'], mcp: { allowed: false, patterns: [] } },
    });
});

test('mcp accepts the "*" shorthand as every MCP tool', () => {
    const file = tempFile();
    fs.writeFileSync(file, JSON.stringify({
        modes: {
            agent: { tools: ['read'], mcp: '*' },
            plan: { tools: ['read'], mcp: ['*'] },
        },
    }));
    assert.deepEqual(readModeMcp(file).agent, { allowed: true, patterns: ['*'] });
    assert.deepEqual(readModeMcp(file).plan, { allowed: true, patterns: ['*'] });
});

test('an MCP name in a legacy array enables only the named MCP tools', () => {
    const file = tempFile();
    fs.writeFileSync(file, JSON.stringify({ modes: { agent: ['read', '1c-console__run_1c_code_ro'] } }));
    assert.deepEqual(readModeMcp(file).agent, {
        allowed: true,
        patterns: ['1c-console__run_1c_code_ro'],
    });

    fs.writeFileSync(file, JSON.stringify({ modes: { agent: ['read', 'mcp__*'] } }));
    assert.deepEqual(readModeMcp(file).agent, { allowed: true, patterns: ['mcp__*'] });
});

test('invalid or non-array mode entries fall back to defaults instead of breaking the turn', () => {
    const file = tempFile();
    fs.writeFileSync(file, '{not json');
    assert.deepEqual(readModeTools(file), structuredClone(DEFAULT_MODE_TOOLS));
    fs.writeFileSync(file, JSON.stringify({ modes: { plan: 'read', ask: [42, '', 'grep'] } }));
    assert.deepEqual(readModeTools(file).plan, ['read', 'glob', 'grep', 'print_tree', 'plan', 'question']);
    assert.deepEqual(readModeTools(file).ask, ['grep']);
});

test('matchesTool supports exact ids, prefixes and the all wildcard', () => {
    assert.equal(matchesTool('read', ['read']), true);
    assert.equal(matchesTool('read', ['re*']), true);
    assert.equal(matchesTool('mcp__demo__echo', ['mcp__*']), true);
    assert.equal(matchesTool('coddy_agent:explore', ['coddy_agent:*']), true);
    assert.equal(matchesTool('write', ['read', 'grep']), false);
    assert.equal(matchesTool('write', ['*']), true);
});

test('matchesMcpTool accepts both mcp__server__tool and server__tool spellings', () => {
    const id = 'mcp__1c-console__run_1c_code_ro';
    assert.equal(matchesMcpTool(id, ['1c-console__run_1c_code_ro']), true);
    assert.equal(matchesMcpTool(id, ['1c-console__*']), true);
    assert.equal(matchesMcpTool(id, ['mcp__1c-console__run_1c_code_ro']), true);
    assert.equal(matchesMcpTool(id, ['*']), true);
    assert.equal(matchesMcpTool(id, ['v8help__*']), false);
});

test('ensureModeTools creates the file once and leaves an edited file alone', () => {
    const file = tempFile();
    assert.equal(ensureModeTools(file), true);
    const created = JSON.parse(fs.readFileSync(file, 'utf8'));
    assert.deepEqual(created, {
        modes: {
            agent: { tools: ['*'], mcp: true },
            plan: { tools: ['read', 'glob', 'grep', 'print_tree', 'plan', 'question'], mcp: false },
            ask: { tools: ['read', 'glob', 'grep', 'print_tree', 'question'], mcp: false },
        },
    });
    fs.writeFileSync(file, JSON.stringify({ modes: { agent: ['read'] } }));
    assert.equal(ensureModeTools(file), false);
    assert.deepEqual(readModeTools(file).agent, ['read']);
});
