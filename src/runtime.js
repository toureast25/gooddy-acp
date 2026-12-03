const fs = require('fs');
const os = require('os');
const path = require('path');
const https = require('https');
const { execFileSync } = require('child_process');

const RUNTIME_DIR = path.join(__dirname, '..', 'runtime');
const NODE_NAME = process.platform === 'win32' ? 'node.exe' : 'node';
const NODE_PATH = path.join(RUNTIME_DIR, NODE_NAME);
const ARCHIVE = path.join(RUNTIME_DIR, 'node.tar.gz');
const NODE_VERSION = String(process.env.GOODDY_NODE_VERSION || 'v24.20.0').trim();
// The provider uses global fetch, AbortSignal.timeout and node:test, so Node 20
// is the floor. Anything older is replaced by the portable runtime.
const MINIMUM_MAJOR = 20;

function bundledNodeIn(dir) {
    const candidate = path.join(dir, NODE_NAME);
    try {
        return fs.statSync(candidate).isFile() ? candidate : '';
    } catch {
        return '';
    }
}

function bundledNode() {
    return bundledNodeIn(RUNTIME_DIR);
}

function nodePlatform() {
    return process.platform === 'win32' ? 'win' : process.platform === 'darwin' ? 'darwin' : 'linux';
}

function nodeArch() {
    return process.arch === 'arm64' ? 'arm64' : 'x64';
}

/**
 * The archive Node.js publishes for this platform. Windows gets a zip, the
 * other platforms keep their usual tarball, so one URL builder serves all.
 */
function nodeArchiveName(version = NODE_VERSION, platform = nodePlatform(), arch = nodeArch()) {
    const extension = platform === 'win' ? 'zip' : platform === 'darwin' ? 'tar.gz' : 'tar.xz';
    return `node-${version}-${platform}-${arch}.${extension}`;
}

function nodeDownloadUrl(version = NODE_VERSION) {
    return `https://nodejs.org/dist/${version}/${nodeArchiveName(version)}`;
}

function tarExecutable() {
    return process.platform === 'win32'
        ? path.join(process.env.SystemRoot || 'C:\\Windows', 'System32', 'tar.exe')
        : 'tar';
}

function findFile(directory, name) {
    let entries;
    try {
        entries = fs.readdirSync(directory, { withFileTypes: true });
    } catch {
        return '';
    }
    for (const entry of entries) {
        const full = path.join(directory, entry.name);
        if (entry.isFile() && entry.name === name) return full;
        if (entry.isDirectory()) {
            const nested = findFile(full, name);
            if (nested) return nested;
        }
    }
    return '';
}

/**
 * Unpack a Node archive into the runtime folder. Windows has tar.exe (bsdtar)
 * since Windows 10 and it reads zip as well, so no Node, no 7-Zip and no
 * installer is needed to obtain the runtime.
 */
function extractNodeArchive(archive, target = NODE_PATH) {
    if (!fs.existsSync(archive)) return '';
    const work = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-node-'));
    try {
        const flags = archive.endsWith('.zip') ? '-xf' : archive.endsWith('.tar.xz') ? '-xJf' : '-xzf';
        execFileSync(tarExecutable(), [flags, archive, '-C', work], {
            stdio: 'ignore',
            timeout: 300000,
            windowsHide: true,
        });
        const found = findFile(work, NODE_NAME);
        if (!found) return '';
        fs.mkdirSync(path.dirname(target), { recursive: true });
        fs.copyFileSync(found, target);
        if (process.platform !== 'win32') fs.chmodSync(target, 0o755);
        return target;
    } catch {
        return '';
    } finally {
        fs.rmSync(work, { recursive: true, force: true });
    }
}

/**
 * The portable runtime may still be shipped compressed next to the provider.
 * Unpacking it locally keeps a machine without network usable.
 */
function extractBundledNode() {
    return extractNodeArchive(ARCHIVE);
}

function downloadFile(url, destination, redirects = 5) {
    return new Promise((resolve, reject) => {
        const request = https.get(url, { timeout: 120000 }, (response) => {
            const status = response.statusCode || 0;
            if (status >= 300 && status < 400 && response.headers.location) {
                response.resume();
                if (redirects <= 0) {
                    reject(new Error('too many redirects for ' + url));
                    return;
                }
                const next = new URL(response.headers.location, url).toString();
                downloadFile(next, destination, redirects - 1).then(resolve, reject);
                return;
            }
            if (status !== 200) {
                response.resume();
                reject(new Error('HTTP ' + status + ' for ' + url));
                return;
            }
            const file = fs.createWriteStream(destination);
            response.pipe(file);
            file.on('error', reject);
            file.on('finish', () => file.close(() => resolve(destination)));
        });
        request.on('error', reject);
        request.on('timeout', () => request.destroy(new Error('download timed out: ' + url)));
    });
}

/**
 * Make sure runtime/node.exe exists: reuse it, unpack a shipped archive, or
 * fetch the official build from nodejs.org. Downloading is opt-in because the
 * provider must also work offline and inside tests.
 */
async function ensureRuntime(options = {}) {
    const {
        allowDownload = false,
        force = false,
        log = () => {},
        fetchFile = downloadFile,
        version = NODE_VERSION,
        dir = RUNTIME_DIR,
    } = options;
    if (!force) {
        const existing = bundledNodeIn(dir);
        if (existing) return existing;
    }
    fs.mkdirSync(dir, { recursive: true });
    const target = path.join(dir, NODE_NAME);
    const local = extractNodeArchive(path.join(dir, 'node.tar.gz'), target);
    if (local) {
        log('runtime/' + NODE_NAME + ': unpacked from node.tar.gz');
        return local;
    }
    if (!allowDownload) return '';
    const url = nodeDownloadUrl(version);
    const archive = path.join(dir, path.basename(url));
    log('runtime/' + NODE_NAME + ': downloading ' + url);
    try {
        await fetchFile(url, archive);
        const unpacked = extractNodeArchive(archive, target);
        if (!unpacked) throw new Error('the downloaded archive has no ' + NODE_NAME);
        log('runtime/' + NODE_NAME + ': ready (' + (fs.statSync(unpacked).size / 1024 / 1024).toFixed(1) + ' MB)');
        return unpacked;
    } finally {
        fs.rmSync(archive, { force: true });
    }
}

function resolveNodeFrom(dir, fallback = process.execPath) {
    return bundledNodeIn(dir) || fallback;
}

// The provider is a plain Node program, so a Node that already runs on the
// machine is the natural choice: it is the one the user installed, it gets the
// updates, and it needs no second 89 MB copy on disk.
function processMajor(version = process.version) {
    return Number(String(version || '').replace(/^v/, '').split('.')[0]) || 0;
}

function systemNode(executable = process.execPath, version = process.version) {
    return processMajor(version) >= MINIMUM_MAJOR ? executable : '';
}

/**
 * The Node executable the provider should use: the system Node that runs setup
 * when it is new enough, otherwise the portable runtime (shipped or
 * downloaded), and finally the current process as a last resort.
 */
function resolveNode() {
    return systemNode() || bundledNode() || extractBundledNode() || process.execPath;
}

function runtimeHint() {
    return 'runtime/' + NODE_NAME + ' is missing; run `gooddy-acp runtime` (or bin\\ensure-runtime.cmd) to download it';
}

module.exports = {
    ARCHIVE,
    NODE_NAME,
    NODE_PATH,
    NODE_VERSION,
    RUNTIME_DIR,
    bundledNode,
    bundledNodeIn,
    downloadFile,
    ensureRuntime,
    extractBundledNode,
    extractNodeArchive,
    nodeArchiveName,
    nodeDownloadUrl,
    processMajor,
    resolveNode,
    resolveNodeFrom,
    systemNode,
    runtimeHint,
    MINIMUM_MAJOR,
};
