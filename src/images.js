// Pictures Google generates for an answer have to reach Coddy as a URL in the
// answer text: Coddy's ACP client drops image content blocks (they end up as
// the literal "[image]"), and its Markdown renderer refuses data: images.
//
// The provider therefore keeps the bytes in its own store and serves them over
// a loopback HTTP server, so the answer carries a normal http image link.
// The chosen port is remembered, so links in older messages keep working after
// a restart while the process is alive.

const fs = require('fs');
const os = require('os');
const path = require('path');
const http = require('http');
const crypto = require('crypto');

const EXTENSIONS = {
    'image/png': '.png',
    'image/jpeg': '.jpg',
    'image/gif': '.gif',
    'image/webp': '.webp',
};
const NAME_PATTERN = /^[a-f0-9]{16,64}\.(?:png|jpg|gif|webp)$/;

function storeDirectory(home) {
    return path.join(home || os.homedir(), 'gooddy', 'images');
}

function portFile(home) {
    return path.join(home || os.homedir(), 'gooddy', 'image-port');
}

class ImageServer {
    constructor(home, options = {}) {
        this.home = home;
        this.directory = storeDirectory(home);
        this.port = Number(options.port) || 0;
        this.server = null;
        this.url = '';
    }

    savedPort() {
        try {
            const value = Number(fs.readFileSync(portFile(this.home), 'utf8').trim());
            return Number.isInteger(value) && value > 0 && value < 65536 ? value : 0;
        } catch {
            return 0;
        }
    }

    rememberPort() {
        try {
            fs.mkdirSync(path.dirname(portFile(this.home)), { recursive: true });
            fs.writeFileSync(portFile(this.home), String(this.port));
        } catch {}
    }

    listen(port) {
        return new Promise((resolve, reject) => {
            const server = http.createServer((request, response) => this.handle(request, response));
            const fail = (error) => {
                server.removeListener('listening', ready);
                reject(error);
            };
            const ready = () => {
                server.removeListener('error', fail);
                resolve(server);
            };
            server.once('error', fail);
            server.once('listening', ready);
            server.listen(port, '127.0.0.1');
        });
    }

    async ensureServer() {
        if (this.server) return this.server;
        const preferred = this.port || this.savedPort();
        try {
            this.server = await this.listen(preferred);
        } catch (error) {
            if (!preferred || error.code !== 'EADDRINUSE') throw error;
            this.server = await this.listen(0);
        }
        this.server.unref?.();
        this.port = this.server.address().port;
        this.url = 'http://127.0.0.1:' + this.port;
        this.rememberPort();
        return this.server;
    }

    handle(request, response) {
        const prefix = '/gooddy-images/';
        const url = new URL(request.url || '/', 'http://127.0.0.1');
        const name = url.pathname.startsWith(prefix) ? url.pathname.slice(prefix.length) : '';
        if ((request.method !== 'GET' && request.method !== 'HEAD') || !NAME_PATTERN.test(name)) {
            response.writeHead(404, { 'content-type': 'text/plain; charset=utf-8' });
            response.end('not found');
            return;
        }
        let bytes;
        try {
            bytes = fs.readFileSync(path.join(this.directory, name));
        } catch {
            response.writeHead(404, { 'content-type': 'text/plain; charset=utf-8' });
            response.end('not found');
            return;
        }
        const type = Object.entries(EXTENSIONS).find(([, ext]) => name.endsWith(ext))?.[0] || 'application/octet-stream';
        response.writeHead(200, {
            'content-type': type,
            'content-length': bytes.length,
            'cache-control': 'public, max-age=31536000, immutable',
        });
        if (request.method === 'HEAD') response.end();
        else response.end(bytes);
    }

    async publish(buffer, mimeType) {
        const data = Buffer.from(buffer || []);
        if (!data.length) throw new Error('Image is empty');
        const extension = EXTENSIONS[String(mimeType || '').toLowerCase()] || '.jpg';
        const name = crypto.createHash('sha256').update(data).digest('hex').slice(0, 32) + extension;
        fs.mkdirSync(this.directory, { recursive: true });
        fs.writeFileSync(path.join(this.directory, name), data);
        await this.ensureServer();
        return this.url + '/gooddy-images/' + name;
    }

    async close() {
        if (!this.server) return;
        const server = this.server;
        this.server = null;
        await new Promise((resolve) => server.close(resolve));
    }
}

function imageMarkdown(url, alt) {
    const text = String(alt || 'Изображение от Google AI').replace(/[[\]]/g, '').trim() || 'Изображение от Google AI';
    return '![' + text + '](' + url + ')';
}

module.exports = { ImageServer, imageMarkdown, storeDirectory };
