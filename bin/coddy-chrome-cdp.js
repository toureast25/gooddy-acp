#!/usr/bin/env node
// Browser launcher for: coddy desktop --browser <bin/coddy-chrome-cdp.cmd>
//
// Coddy starts the browser with a profile of its own
// (<home>/desktop/profiles/coddy-chrome-cdp) when --browser points at a custom
// executable. That profile has no Google session, so gooddy-acp could not use
// AI Mode. This wrapper keeps Coddy's own Chrome profile
// (<home>/desktop/profiles/chrome), adds the DevTools port, and leaves the
// window exactly as Coddy would open it.
const { spawn } = require('node:child_process');
const os = require('node:os');
const path = require('node:path');
const { findChrome } = require('../src/chrome');

const home = path.resolve(process.env.CODDY_HOME || path.join(os.homedir(), '.coddy'));
const profile = path.join(home, 'desktop', 'profiles', 'chrome');
const port = String(process.env.GOODDY_CDP_PORT || '9222').trim();
const browser = process.env.GOODDY_CHROME_PATH || findChrome();

if (!browser) {
    console.error('gooddy-acp: Chrome was not found. Set GOODDY_CHROME_PATH to chrome.exe');
    process.exit(1);
}

const args = process.argv.slice(2).filter((arg) => {
    const value = String(arg || '').toLowerCase();
    return !value.startsWith('--user-data-dir=') && !value.startsWith('--remote-debugging-port=');
});

const child = spawn(browser, [
    '--remote-debugging-port=' + port,
    '--user-data-dir=' + profile,
    ...args,
], { stdio: 'inherit', windowsHide: false });

const forward = (signal) => {
    try { child.kill(signal); } catch {}
};
process.on('SIGINT', () => forward('SIGINT'));
process.on('SIGTERM', () => forward('SIGTERM'));

child.on('error', (error) => {
    console.error('gooddy-acp: cannot start ' + browser + ': ' + error.message);
    process.exit(1);
});
child.on('exit', (code, signal) => {
    process.exit(code === null ? (signal ? 1 : 0) : code);
});
