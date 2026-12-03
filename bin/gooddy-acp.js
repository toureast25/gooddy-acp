#!/usr/bin/env node
const { loadConfig } = require('../src/config');
const { CdpBrowser } = require('../src/cdp-browser');
const { GoogleAiMode } = require('../src/google-ai-mode');
const { createAgent } = require('../src/agent');
const { stdioPeer } = require('../src/rpc');
const { ensureModeTools } = require('../src/mode-tools');
const { desktopUrl, desktopProfile, processesUsingProfile } = require('../src/chrome');

// Chrome over the DevTools protocol is the only driver: the provider launches
// or attaches to its own Chrome and needs nothing else to reach Google.
function createBrowser(config) {
    return new CdpBrowser(config);
}

async function main() {
    const command = process.argv[2] || 'acp';
    const config = loadConfig();
    if (command === 'acp') ensureModeTools(config.modesConfigPath);
    if (command === 'setup') {
        const { setup } = require('../src/setup');
        return setup(config, process.argv.slice(3));
    }
    if (command === 'doctor') {
        const { doctor } = require('../src/setup');
        return doctor(config);
    }
    if (command === 'recover') {
        const { recover } = require('../src/recover');
        return recover(config, process.argv.slice(3));
    }
    if (command === 'runtime') {
        const { ensureRuntime, runtimeHint } = require('../src/runtime');
        const force = process.argv.includes('--force');
        const node = await ensureRuntime({ allowDownload: true, force, log: (line) => console.log(line) });
        if (!node) throw new Error(runtimeHint());
        console.log('Runtime: ' + node);
        return;
    }
    if (command === 'inspect') {
        const { inspect } = require('../src/inspect');
        await inspect(config, process.argv.slice(3));
        // A Chrome the provider did not launch keeps its handles, so the CLI
        // would wait for it forever after the report is printed.
        process.exit(0);
    }
    if (command !== 'acp') throw new Error('Unknown command: ' + command);

    const log = (...args) => {
        if (config.debug) console.error('[gooddy-acp]', ...args);
    };
    const browser = createBrowser(config);
    const aiMode = new GoogleAiMode(browser, config);
    const agent = createAgent({ config, browser: aiMode, log });
    const peer = stdioPeer(agent);
    agent.setPeer(peer);
    const stop = async () => {
        peer.close();
        await agent.dispose();
        process.exit(0);
    };
    process.on('SIGINT', stop);
    process.on('SIGTERM', stop);

    // Closing the Coddy window may leave `coddy desktop` serving in its
    // terminal. The agent has nothing to answer without that window, so it
    // ends too. Two empty scans guard against a transient PowerShell failure.
    if (desktopUrl(config.home)) {
        let misses = 0;
        const timer = setInterval(() => {
            if (!desktopUrl(config.home)) return;
            const windows = processesUsingProfile(desktopProfile(config.home))
                .filter((row) => /--app=/.test(row.commandLine));
            if (windows.length) {
                misses = 0;
                return;
            }
            misses++;
            if (misses >= 2) stop();
        }, 20000);
        timer.unref?.();
    }
}

main().catch((error) => {
    console.error('[gooddy-acp] ' + error.message);
    process.exitCode = 1;
});
