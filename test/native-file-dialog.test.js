const test = require('node:test');
const assert = require('node:assert/strict');
const { EventEmitter } = require('events');
const { PassThrough } = require('stream');
const { fillFileDialog } = require('../src/native-file-dialog');

function fakeChild() {
    const child = new EventEmitter();
    child.stdout = new PassThrough();
    child.stderr = new PassThrough();
    child.stdin = new PassThrough();
    child.input = '';
    child.killed = false;
    child.stdin.on('data', (chunk) => { child.input += chunk; });
    child.kill = () => { child.killed = true; };
    return child;
}

function turn() {
    return new Promise((resolve) => setImmediate(resolve));
}

test('native file dialog waits for the opener and accepts a successful result', { skip: process.platform !== 'win32' }, async () => {
    const child = fakeChild();
    let opened = 0;
    const pending = fillFileDialog('C:\\temp\\diagram.png', {
        onReady: () => { opened++; },
    }, () => child);
    child.stdout.write('READY\n');
    await turn();
    assert.equal(opened, 1);
    child.stdout.write('1234\n{"ok":true}\n');
    await turn();
    assert.deepEqual(await pending, { ok: true });
});

test('native file dialog cancellation closes the helper before rejecting', { skip: process.platform !== 'win32' }, async () => {
    const child = fakeChild();
    const controller = new AbortController();
    const pending = fillFileDialog('C:\\temp\\notes.md', {
        onReady: () => {},
        signal: controller.signal,
    }, () => child);
    const rejected = assert.rejects(pending, (error) => error.name === 'AbortError');
    child.stdout.write('READY\n1234\n');
    await turn();
    controller.abort();
    assert.equal(child.input, 'CANCEL\n');
    assert.equal(child.killed, false);
    child.emit('exit', 1);
    await rejected;
});

test('native file dialog serializes selections and cancels after an opener failure', { skip: process.platform !== 'win32' }, async () => {
    const child = fakeChild();
    const pending = fillFileDialog('C:\\temp\\notes.md', {
        onReady: () => { throw new Error('click failed'); },
    }, () => child);
    const rejected = assert.rejects(pending, /click failed/);
    child.stdout.write('READY\n');
    await turn();
    assert.equal(child.input, 'CANCEL\n');
    await assert.rejects(fillFileDialog('C:\\temp\\other.png', { onReady: () => {} }, () => fakeChild()), /already running/);
    child.emit('exit', 1);
    await rejected;
});
