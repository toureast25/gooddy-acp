const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { pathToFileURL } = require('url');
const { parsePrompt, MAX_FILE_BYTES } = require('../src/attachments');

function workspace(t) {
    const cwd = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-attachments-'));
    t.after(() => fs.rmSync(cwd, { recursive: true, force: true }));
    return cwd;
}

test('returns embedded text and workspace text resources as file attachments', (t) => {
    const cwd = workspace(t);
    fs.writeFileSync(path.join(cwd, 'notes.md'), '# Notes\nKeep this.');
    const parsed = parsePrompt([
        { type: 'text', text: 'Review these files' },
        { type: 'resource', resource: { uri: 'memory://session', text: 'Previous decision: use ACP.' } },
        { type: 'resource_link', name: 'notes.md', uri: pathToFileURL(path.join(cwd, 'notes.md')).href },
    ], cwd);
    assert.equal(parsed.text, 'Review these files');
    assert.deepEqual(parsed.attachments.map((item) => item.name), ['session.txt', 'notes.md']);
    assert.equal(parsed.attachments[0].data.toString(), 'Previous decision: use ACP.');
    assert.equal(parsed.attachments[1].data.toString(), '# Notes\nKeep this.');
});

test('reads local text paths and binary files through the same attachment path', (t) => {
    const cwd = workspace(t);
    fs.writeFileSync(path.join(cwd, 'code.js'), 'module.exports = 1;');
    fs.writeFileSync(path.join(cwd, 'diagram.png'), Buffer.from([137, 80, 78, 71]));
    const text = parsePrompt([{ type: 'resource_link', uri: path.join(cwd, 'code.js') }], cwd);
    assert.equal(text.text, '');
    assert.equal(text.attachments[0].name, 'code.js');
    assert.equal(text.attachments[0].data.toString(), 'module.exports = 1;');
    const binary = parsePrompt([{ type: 'resource_link', uri: pathToFileURL(path.join(cwd, 'diagram.png')).href }], cwd);
    assert.equal(binary.attachments.length, 1);
    assert.equal(binary.attachments[0].name, 'diagram.png');
    assert.equal(binary.attachments[0].mimeType, 'image/png');
    assert.deepEqual(binary.attachments[0].data, Buffer.from([137, 80, 78, 71]));
});

test('decodes ACP image blocks and rejects invalid image data', (t) => {
    const cwd = workspace(t);
    const parsed = parsePrompt([
        { type: 'text', text: 'Describe the image' },
        { type: 'image', mimeType: 'image/png', data: Buffer.from([137, 80, 78, 71]).toString('base64') },
    ], cwd);
    assert.equal(parsed.attachments[0].name, 'image-1.png');
    assert.equal(parsed.attachments[0].mimeType, 'image/png');
    assert.deepEqual(parsed.attachments[0].data, Buffer.from([137, 80, 78, 71]));
    assert.throws(() => parsePrompt([{ type: 'image', data: 'not base64!' }], cwd), /invalid base64/);
});

test('keeps web links as context and rejects paths outside the workspace', (t) => {
    const cwd = workspace(t);
    const outside = path.join(os.tmpdir(), path.basename(cwd) + '-outside.txt');
    fs.writeFileSync(outside, 'private');
    t.after(() => fs.rmSync(outside, { force: true }));
    const parsed = parsePrompt([{ type: 'resource_link', uri: 'https://example.com/docs', name: 'Docs' }], cwd);
    assert.match(parsed.text, /https:\/\/example\.com\/docs/);
    assert.throws(() => parsePrompt([{ type: 'resource_link', uri: outside }], cwd), /outside the session workspace/);
    assert.throws(() => parsePrompt([{ type: 'resource_link', uri: path.join(cwd, '..', path.basename(outside)) }], cwd), /outside the session workspace/);
});

test('rejects files over the browser transfer limit', (t) => {
    const cwd = workspace(t);
    const file = path.join(cwd, 'large.bin');
    const descriptor = fs.openSync(file, 'w');
    fs.ftruncateSync(descriptor, MAX_FILE_BYTES + 1);
    fs.closeSync(descriptor);
    assert.throws(() => parsePrompt([{ type: 'resource_link', uri: file }], cwd), /32 MiB/);
});
