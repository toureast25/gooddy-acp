const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { execFileSync } = require('child_process');
const {
    bundledNodeIn,
    ensureRuntime,
    extractNodeArchive,
    MINIMUM_MAJOR,
    nodeArchiveName,
    nodeDownloadUrl,
    processMajor,
    resolveNode,
    resolveNodeFrom,
    systemNode,
} = require('../src/runtime');

const NODE_NAME = process.platform === 'win32' ? 'node.exe' : 'node';

function tarExecutable() {
    return process.platform === 'win32'
        ? path.join(process.env.SystemRoot || 'C:\\Windows', 'System32', 'tar.exe')
        : 'tar';
}

function hasTar() {
    try {
        execFileSync(tarExecutable(), ['--version'], { stdio: 'ignore' });
        return true;
    } catch {
        return false;
    }
}

// A real archive keeps the test on the same code path as a download: tar.exe
// unpacks it, the runtime copies node.exe out and removes the archive.
function buildArchive(payload = 'portable node') {
    const work = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-node-src-'));
    fs.writeFileSync(path.join(work, NODE_NAME), payload);
    const archive = path.join(work, 'node.tar.gz');
    execFileSync(tarExecutable(), ['-czf', archive, '-C', work, NODE_NAME], { stdio: 'ignore' });
    return archive;
}

test('a bundled node executable is preferred over the running one', () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-runtime-'));
    const node = path.join(dir, NODE_NAME);
    fs.writeFileSync(node, '');
    assert.equal(bundledNodeIn(dir), node);
    assert.equal(resolveNodeFrom(dir, 'fallback-node'), node);
});

test('resolveNodeFrom falls back when the bundled runtime is absent', () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-runtime-'));
    assert.equal(bundledNodeIn(dir), '');
    assert.equal(resolveNodeFrom(dir, 'fallback-node'), 'fallback-node');
});

test('nodeArchiveName follows the platform packaging', () => {
    assert.equal(nodeArchiveName('v24.20.0', 'win', 'x64'), 'node-v24.20.0-win-x64.zip');
    assert.equal(nodeArchiveName('v24.20.0', 'linux', 'x64'), 'node-v24.20.0-linux-x64.tar.xz');
    assert.equal(nodeArchiveName('v24.20.0', 'darwin', 'arm64'), 'node-v24.20.0-darwin-arm64.tar.gz');
    assert.equal(nodeDownloadUrl('v24.20.0'), 'https://nodejs.org/dist/v24.20.0/' + nodeArchiveName('v24.20.0'));
});

test('resolveNode prefers the system Node that runs setup', () => {
    assert.ok(processMajor() >= MINIMUM_MAJOR, 'the suite itself needs Node ' + MINIMUM_MAJOR + '+');
    assert.equal(systemNode(), process.execPath);
    assert.equal(resolveNode(), process.execPath);
});

test('a system Node below the floor is not offered to the provider', () => {
    assert.equal(processMajor('v18.19.0'), 18);
    assert.equal(processMajor('v24.20.0'), 24);
    assert.equal(processMajor('nonsense'), 0);
    assert.equal(systemNode('C:/node18/node.exe', 'v18.19.0'), '');
    assert.equal(systemNode('C:/node20/node.exe', 'v20.11.0'), 'C:/node20/node.exe');
});

test('ensureRuntime keeps an already unpacked runtime', async () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-runtime-'));
    const node = path.join(dir, NODE_NAME);
    fs.writeFileSync(node, 'ready');
    assert.equal(await ensureRuntime({ dir }), node);
});

test('ensureRuntime does not reach the network unless it is allowed', async () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-runtime-'));
    let called = false;
    const result = await ensureRuntime({
        dir,
        fetchFile: async () => { called = true; },
    });
    assert.equal(result, '');
    assert.equal(called, false);
});

test('ensureRuntime unpacks a shipped archive before downloading', { skip: !hasTar() }, async () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-runtime-'));
    fs.copyFileSync(buildArchive('shipped node'), path.join(dir, 'node.tar.gz'));
    let called = false;
    const node = await ensureRuntime({ dir, allowDownload: true, fetchFile: async () => { called = true; } });
    assert.equal(node, path.join(dir, NODE_NAME));
    assert.equal(fs.readFileSync(node, 'utf8'), 'shipped node');
    assert.equal(called, false);
});

test('ensureRuntime downloads the official archive and removes it', { skip: !hasTar() }, async () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-runtime-'));
    const archive = buildArchive('downloaded node');
    const url = nodeDownloadUrl();
    const node = await ensureRuntime({
        dir,
        allowDownload: true,
        fetchFile: async (requested, destination) => {
            assert.equal(requested, url);
            fs.copyFileSync(archive, destination);
        },
    });
    assert.equal(node, path.join(dir, NODE_NAME));
    assert.equal(fs.readFileSync(node, 'utf8'), 'downloaded node');
    assert.equal(fs.existsSync(path.join(dir, path.basename(url))), false);
});

test('a failed download leaves no archive and reports the error', { skip: !hasTar() }, async () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-runtime-'));
    await assert.rejects(
        ensureRuntime({
            dir,
            allowDownload: true,
            fetchFile: async (requested, destination) => {
                fs.writeFileSync(destination, 'broken');
                throw new Error('offline');
            },
        }),
        /offline/,
    );
    assert.equal(fs.existsSync(path.join(dir, path.basename(nodeDownloadUrl()))), false);
});

test('extractNodeArchive finds node.exe inside the release folder', { skip: !hasTar() }, () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-runtime-'));
    const target = path.join(dir, 'nested', NODE_NAME);
    assert.equal(extractNodeArchive(buildArchive('nested node'), target), target);
    assert.equal(fs.readFileSync(target, 'utf8'), 'nested node');
});
