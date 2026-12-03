const path = require('path');
const { spawn } = require('child_process');
const readline = require('readline');

let active = false;

function abortError() {
    return Object.assign(new Error('File dialog selection was cancelled'), { name: 'AbortError' });
}

function fillFileDialog(file, { onReady, signal, timeoutMs = 40000 } = {}, spawnImpl = spawn) {
    if (process.platform !== 'win32') return Promise.reject(new Error('Native file dialog automation is supported only on Windows'));
    if (active) return Promise.reject(new Error('Another native file dialog selection is already running'));
    if (typeof onReady !== 'function') return Promise.reject(new Error('No file dialog opener was provided'));
    active = true;
    return new Promise((resolve, reject) => {
        let child;
        try {
            child = spawnImpl('powershell.exe', [
                '-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass',
                '-File', path.join(__dirname, 'select-file-dialog.ps1'),
                '-Path', file,
                '-TimeoutSeconds', String(Math.max(1, Math.floor(timeoutMs / 1000) - 5)),
            ], { windowsHide: true, stdio: ['pipe', 'pipe', 'pipe'] });
        } catch (error) {
            active = false;
            reject(error);
            return;
        }
        let settled = false;
        let ready = false;
        let stopError = null;
        let stderr = '';
        let fallback;
        const finish = (error, value) => {
            if (settled) return;
            settled = true;
            active = false;
            clearTimeout(timer);
            clearTimeout(fallback);
            signal?.removeEventListener('abort', abort);
            if (error) reject(error);
            else resolve(value);
        };
        const stop = (error) => {
            if (settled || stopError) return;
            stopError = error;
            try {
                child.stdin.write('CANCEL\n');
            } catch {
                child.kill();
            }
            fallback = setTimeout(() => child.kill(), 2000);
        };
        const abort = () => stop(abortError());
        const timer = setTimeout(() => stop(new Error('Windows file dialog selection timed out')), timeoutMs);
        signal?.addEventListener('abort', abort, { once: true });
        if (signal?.aborted) return abort();
        child.stdin.on('error', () => {});
        child.stderr.on('data', (chunk) => { stderr = (stderr + chunk).slice(-4000); });
        const lines = readline.createInterface({ input: child.stdout, crlfDelay: Infinity });
        lines.on('line', (line) => {
            if (line === 'READY') {
                if (ready) return;
                ready = true;
                try {
                    Promise.resolve(onReady()).catch(stop);
                } catch (error) {
                    stop(error);
                }
                return;
            }
            if (/^\d+$/.test(line)) return;
            let result;
            try {
                result = JSON.parse(line);
            } catch {
                return;
            }
            if (result.ok) finish(null, result);
            else finish(stopError || new Error(result.error || 'Windows file dialog selection failed'));
        });
        child.on('error', (error) => finish(stopError || error));
        child.on('exit', (code) => {
            lines.close();
            if (!settled) {
                finish(stopError || new Error('Windows file dialog helper exited' + (code ? ' with code ' + code : '') + (stderr ? ': ' + stderr.trim() : '')));
            }
        });
    });
}

module.exports = { fillFileDialog };
