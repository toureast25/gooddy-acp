const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { createBasicTools } = require('../src/basic-tools');

function workspace() {
    return fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-basic-'));
}

function tool(tools, id) {
    const found = tools.find((entry) => entry.id === id);
    assert.ok(found, 'missing tool ' + id);
    return found;
}

test('basic toolset contains read, glob, grep, print_tree, write and run_command', () => {
    const tools = createBasicTools({ cwd: workspace() });
    assert.deepEqual(tools.map((entry) => entry.id), ['read', 'glob', 'grep', 'print_tree', 'write', 'run_command']);
    for (const entry of tools) {
        assert.equal(entry.tool.name, entry.id);
        assert.equal(entry.tool.inputSchema.type, 'object');
    }
    assert.deepEqual(tool(tools, 'read').tool.inputSchema.required, ['path']);
    assert.deepEqual(tool(tools, 'glob').tool.inputSchema.required, ['pattern']);
    assert.deepEqual(tool(tools, 'grep').tool.inputSchema.required, ['pattern']);
    assert.deepEqual(tool(tools, 'print_tree').tool.inputSchema.required, undefined);
    assert.deepEqual(tool(tools, 'write').tool.inputSchema.required, ['path', 'content']);
    assert.deepEqual(tool(tools, 'run_command').tool.inputSchema.required, ['command']);
});

test('glob finds files by name across folders and print_tree shows the layout', async () => {
    const cwd = workspace();
    fs.mkdirSync(path.join(cwd, 'src', 'nested'), { recursive: true });
    fs.writeFileSync(path.join(cwd, 'src', 'a.bsl'), 'alpha');
    fs.writeFileSync(path.join(cwd, 'src', 'nested', 'b.bsl'), 'beta');
    fs.writeFileSync(path.join(cwd, 'readme.md'), 'docs');
    const glob = tool(createBasicTools({ cwd }), 'glob');
    const bsl = await glob.handler({ pattern: '**/*.bsl' });
    assert.match(bsl, /Found 2 file\(s\)/);
    assert.match(bsl, /src\/a\.bsl/);
    assert.match(bsl, /src\/nested\/b\.bsl/);
    assert.match(await glob.handler({ pattern: '*.md' }), /readme\.md/);
    assert.match(await glob.handler({ pattern: '*.zip' }), /No files match/);

    const tree = tool(createBasicTools({ cwd }), 'print_tree');
    const flat = await tree.handler({ depth: 1 });
    assert.match(flat, /^\.\/$\n/m);
    assert.match(flat, /readme\.md/);
    assert.match(flat, /src\//);
    assert.doesNotMatch(flat, /a\.bsl/);
    const deep = await tree.handler({ depth: 2 });
    assert.match(deep, /a\.bsl/);
    assert.match(deep, /nested\//);
});

test('read returns numbered lines, pages with offset and strips a BOM', async () => {
    const cwd = workspace();
    fs.writeFileSync(path.join(cwd, 'demo.txt'), Buffer.concat([
        Buffer.from([0xef, 0xbb, 0xbf]),
        Buffer.from('alpha\r\nbeta\r\ngamma\r\n', 'utf8'),
    ]));
    const read = tool(createBasicTools({ cwd }), 'read');
    assert.equal(await read.handler({ path: 'demo.txt' }), '1: alpha\n2: beta\n3: gamma');
    assert.equal(await read.handler({ path: 'demo.txt', offset: 2, limit: 1 }), '2: beta\n... [demo.txt: lines 2-2 of 3; continue with offset=3]');
    assert.match(await read.handler({ path: 'demo.txt', offset: 9 }), /has 3 line\(s\)/);
    await assert.rejects(read.handler({ path: 'missing.txt' }), /cannot open missing\.txt/);
    await assert.rejects(read.handler({ path: '.' }), /is a directory/);
});

test('grep searches file contents with include filters and reports nothing found', async () => {
    const cwd = workspace();
    fs.mkdirSync(path.join(cwd, 'src', 'nested'), { recursive: true });
    fs.writeFileSync(path.join(cwd, 'src', 'a.bsl'), 'Процедура Тест()\nКонецПроцедуры\n');
    fs.writeFileSync(path.join(cwd, 'src', 'nested', 'b.st'), 'Процедура Тест()\n');
    const grep = tool(createBasicTools({ cwd }), 'grep');
    const all = await grep.handler({ pattern: 'Тест' });
    assert.match(all, /Found 2 match\(es\) in 2 file\(s\)/);
    assert.match(all, /src\/a\.bsl:1:/);
    assert.match(all, /src\/nested\/b\.st:1:/);
    const filtered = await grep.handler({ pattern: 'тест', include: '*.bsl' });
    assert.match(filtered, /Found 1 match\(es\)/);
    assert.doesNotMatch(filtered, /b\.st/);
    assert.match(await grep.handler({ pattern: 'НетТакого' }), /No matches/);
    await assert.rejects(grep.handler({ pattern: '(' }), /invalid regular expression/);
});

test('write creates parent directories and replaces content', async () => {
    const cwd = workspace();
    const write = tool(createBasicTools({ cwd }), 'write');
    assert.match(await write.handler({ path: 'deep/inner/out.txt', content: 'привет' }), /^Wrote 12 bytes to deep\/inner\/out\.txt$/);
    assert.equal(fs.readFileSync(path.join(cwd, 'deep', 'inner', 'out.txt'), 'utf8'), 'привет');
    await write.handler({ path: 'deep/inner/out.txt', content: 'x' });
    assert.equal(fs.readFileSync(path.join(cwd, 'deep', 'inner', 'out.txt'), 'utf8'), 'x');
});

test('run_command returns exit code, stdout and stderr in the workspace', async () => {
    const cwd = workspace();
    const run = tool(createBasicTools({ cwd }), 'run_command');
    const command = process.platform === 'win32'
        ? "Write-Output ('dir=' + (Get-Location).Path); [Console]::Error.WriteLine('oops'); exit 3"
        : "printf 'dir=%s\\n' \"$PWD\"; printf 'oops\\n' >&2; exit 3";
    const result = await run.handler({ command });
    assert.equal(result.isError, false);
    assert.match(result.text, /exit_code: 3/);
    assert.match(result.text, /dir=.*gooddy-basic-/);
    assert.match(result.text, /stderr:\noops/);
    assert.match(await (await run.handler({ command: process.platform === 'win32' ? 'exit 0' : 'true' })).text, /exit_code: 0/);
});
