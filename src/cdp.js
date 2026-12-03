const DEFAULT_TIMEOUT_MS = 30000;

function abortError() {
    return Object.assign(new Error('Operation cancelled'), { name: 'AbortError' });
}

function sleep(ms, signal) {
    return new Promise((resolve, reject) => {
        if (signal?.aborted) return reject(abortError());
        const timer = setTimeout(resolve, ms);
        signal?.addEventListener('abort', () => {
            clearTimeout(timer);
            reject(abortError());
        }, { once: true });
    });
}

/**
 * Minimal Chrome DevTools Protocol client over the browser WebSocket.
 * Sessions are flat: one connection, many `Target.attachToTarget` session ids.
 */
class CdpConnection {
    constructor(url, dependencies = {}) {
        this.url = url;
        this.WebSocket = dependencies.WebSocket || globalThis.WebSocket;
        this.sleep = dependencies.sleep || sleep;
        this.socket = null;
        this.nextId = 1;
        this.pending = new Map();
        this.listeners = new Set();
        this.closed = false;
    }

    async open(timeoutMs = 15000, signal) {
        if (this.socket && !this.closed) return this;
        const WebSocketImpl = this.WebSocket;
        if (typeof WebSocketImpl !== 'function') {
            throw new Error('This Node.js build has no global WebSocket; Node.js 22 or newer is required for Chrome DevTools');
        }
        const socket = new WebSocketImpl(this.url);
        await new Promise((resolve, reject) => {
            const timer = setTimeout(() => reject(new Error('Timed out connecting to Chrome DevTools at ' + this.url)), timeoutMs);
            const abort = () => {
                clearTimeout(timer);
                try {
                    socket.close();
                } catch {}
                reject(abortError());
            };
            signal?.addEventListener('abort', abort, { once: true });
            socket.addEventListener('open', () => {
                clearTimeout(timer);
                signal?.removeEventListener('abort', abort);
                resolve();
            }, { once: true });
            socket.addEventListener('error', () => {
                clearTimeout(timer);
                signal?.removeEventListener('abort', abort);
                reject(new Error('Chrome DevTools connection failed at ' + this.url));
            }, { once: true });
        });
        socket.addEventListener('message', (event) => this.dispatch(event?.data));
        socket.addEventListener('close', () => this.shutdown());
        this.socket = socket;
        this.closed = false;
        return this;
    }

    shutdown() {
        if (this.closed) return;
        this.closed = true;
        for (const entry of this.pending.values()) entry.reject(new Error('Chrome DevTools connection closed'));
        this.pending.clear();
        this.listeners.clear();
    }

    close() {
        try {
            this.socket?.close();
        } catch {}
        this.shutdown();
    }

    dispatch(raw) {
        if (raw === undefined || raw === null) return;
        let message;
        try {
            message = JSON.parse(typeof raw === 'string' ? raw : Buffer.from(raw).toString('utf8'));
        } catch {
            return;
        }
        if (message.id !== undefined && message.id !== null) {
            const entry = this.pending.get(message.id);
            if (!entry) return;
            this.pending.delete(message.id);
            if (message.error) entry.reject(new Error(message.error.message || 'Chrome DevTools error'));
            else entry.resolve(message.result || {});
            return;
        }
        for (const listener of this.listeners) {
            try {
                listener(message);
            } catch {}
        }
    }

    send(method, params = {}, sessionId = '', timeoutMs = DEFAULT_TIMEOUT_MS) {
        if (!this.socket || this.closed) return Promise.reject(new Error('Chrome DevTools is not connected'));
        const id = this.nextId++;
        const payload = { id, method, params };
        if (sessionId) payload.sessionId = sessionId;
        return new Promise((resolve, reject) => {
            const timer = setTimeout(() => {
                this.pending.delete(id);
                reject(new Error('Chrome DevTools call timed out: ' + method));
            }, timeoutMs);
            this.pending.set(id, {
                resolve: (value) => {
                    clearTimeout(timer);
                    resolve(value);
                },
                reject: (error) => {
                    clearTimeout(timer);
                    reject(error);
                },
            });
            try {
                this.socket.send(JSON.stringify(payload));
            } catch (error) {
                clearTimeout(timer);
                this.pending.delete(id);
                reject(error);
            }
        });
    }

    on(listener) {
        this.listeners.add(listener);
        return () => this.listeners.delete(listener);
    }

    async waitFor(method, sessionId, timeoutMs = DEFAULT_TIMEOUT_MS, signal) {
        return new Promise((resolve, reject) => {
            const done = (error, value) => {
                clearTimeout(timer);
                off();
                signal?.removeEventListener('abort', abort);
                if (error) reject(error);
                else resolve(value);
            };
            const off = this.on((message) => {
                if (message.method !== method) return;
                if (sessionId && message.sessionId && message.sessionId !== sessionId) return;
                done(null, message.params || {});
            });
            const timer = setTimeout(() => done(new Error('Timed out waiting for ' + method)), timeoutMs);
            const abort = () => done(abortError());
            signal?.addEventListener('abort', abort, { once: true });
            if (signal?.aborted) abort();
        });
    }

    async attach(targetId, signal) {
        const attached = await this.send('Target.attachToTarget', { targetId, flatten: true }, '', DEFAULT_TIMEOUT_MS);
        const sessionId = attached.sessionId;
        if (!sessionId) throw new Error('Chrome did not attach to the tab');
        for (const method of ['Page.enable', 'DOM.enable', 'Runtime.enable']) {
            await this.send(method, {}, sessionId).catch(() => {});
        }
        return sessionId;
    }
}

async function fetchDevToolsVersion(url, timeoutMs = 2000) {
    const response = await fetch(url, { signal: AbortSignal.timeout(timeoutMs) });
    if (!response.ok) throw new Error('HTTP ' + response.status);
    const version = await response.json();
    if (!version?.webSocketDebuggerUrl) throw new Error('Chrome DevTools answered without a WebSocket URL');
    return version;
}

module.exports = { CdpConnection, fetchDevToolsVersion, sleep, abortError };
