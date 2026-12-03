const readline = require('readline');

class RpcError extends Error {
    constructor(code, message, data) {
        super(message);
        this.code = code;
        this.data = data;
    }
}

function abortError(message) {
    const error = new Error(message);
    error.name = 'AbortError';
    return error;
}

class RpcPeer {
    constructor(handler, write = (message) => process.stdout.write(JSON.stringify(message) + '\n')) {
        this.handler = handler;
        this.write = write;
        this.pending = new Map();
        this.sequence = 0;
        this.closed = false;
    }

    handleLine(line) {
        let message;
        try {
            message = JSON.parse(line);
        } catch {
            this.write({ jsonrpc: '2.0', id: null, error: { code: -32700, message: 'Parse error' } });
            return;
        }
        if (!message || message.jsonrpc !== '2.0' || typeof message.method !== 'string' && message.id === undefined) {
            if (message && message.id !== undefined && !message.method) this.settle(message);
            else this.write({ jsonrpc: '2.0', id: message?.id ?? null, error: { code: -32600, message: 'Invalid Request' } });
            return;
        }
        if (message.id !== undefined && typeof message.method !== 'string') {
            this.settle(message);
            return;
        }
        if (message.id === undefined) {
            Promise.resolve(this.handler.notification?.(message)).catch((error) => this.logError(error));
            return;
        }
        Promise.resolve(this.handler.request?.(message.method, message.params || {}, message))
            .then((result) => {
                this.write({ jsonrpc: '2.0', id: message.id, result: result ?? null });
                this.handler.sent?.(message.method, message.params || {}, result);
            })
            .catch((error) => this.write({
                jsonrpc: '2.0',
                id: message.id,
                error: {
                    code: error instanceof RpcError ? error.code : -32603,
                    message: error instanceof Error ? error.message : String(error),
                    ...(error?.data ? { data: error.data } : {}),
                },
            }));
    }

    settle(message) {
        const pending = this.pending.get(message.id);
        if (!pending) return;
        this.pending.delete(message.id);
        clearTimeout(pending.timer);
        pending.signal?.removeEventListener('abort', pending.abort);
        if (message.error) pending.reject(new RpcError(message.error.code ?? -32603, message.error.message || 'RPC error', message.error.data));
        else pending.resolve(message.result);
    }

    notify(method, params) {
        if (this.closed) return;
        this.write({ jsonrpc: '2.0', method, params });
    }

    request(method, params = {}, timeoutMs = 120000, signal) {
        if (this.closed) return Promise.reject(new Error('RPC peer is closed'));
        if (signal?.aborted) return Promise.reject(abortError(method + ' was cancelled'));
        const id = ++this.sequence;
        return new Promise((resolve, reject) => {
            const timer = setTimeout(() => {
                this.pending.delete(id);
                signal?.removeEventListener('abort', abort);
                reject(new RpcError(-32603, method + ' timed out'));
            }, timeoutMs);
            const abort = () => {
                clearTimeout(timer);
                this.pending.delete(id);
                reject(abortError(method + ' was cancelled'));
            };
            signal?.addEventListener('abort', abort, { once: true });
            this.pending.set(id, { resolve, reject, timer, abort, signal });
            this.write({ jsonrpc: '2.0', id, method, params });
        });
    }

    close() {
        this.closed = true;
        for (const pending of this.pending.values()) {
            clearTimeout(pending.timer);
            pending.signal?.removeEventListener('abort', pending.abort);
            pending.reject(new RpcError(-32603, 'RPC peer closed'));
        }
        this.pending.clear();
    }

    logError(error) {
        if (process.env.GOODDY_DEBUG) console.error('[gooddy-acp]', error?.message || error);
    }
}

function stdioPeer(handler) {
    const peer = new RpcPeer(handler);
    const input = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
    let closing = false;
    const close = () => {
        if (closing) return;
        closing = true;
        peer.close();
        // The agent owns a Chrome DevTools socket, MCP children and an image
        // server; any of them can keep the event loop alive after the client is
        // gone. The process must end with its parent, so exit once the cleanup
        // settles instead of waiting for every handle to drain.
        const exit = () => process.exit(0);
        Promise.resolve(handler.dispose?.()).catch((error) => peer.logError(error)).finally(exit);
        setTimeout(exit, 3000).unref?.();
    };
    input.on('line', (line) => peer.handleLine(line));
    input.on('close', close);
    process.stdin.on('end', close);
    process.stdin.on('close', close);
    // A killed client may leave the pipe open on Windows. Then the parent pid
    // stops existing, which is the only reliable signal that nobody reads the
    // agent's answers anymore.
    const parentPid = process.ppid;
    if (parentPid) {
        const watchdog = setInterval(() => {
            try {
                process.kill(parentPid, 0);
            } catch {
                close();
            }
        }, 15000);
        watchdog.unref?.();
    }
    return peer;
}

module.exports = { RpcPeer, RpcError, stdioPeer };
