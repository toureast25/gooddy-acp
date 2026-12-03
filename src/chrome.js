const fs = require('fs');
const path = require('path');
const { spawn, execFileSync } = require('child_process');
const { fetchDevToolsVersion, sleep } = require('./cdp');

function chromeCandidates(env = process.env) {
    const candidates = [];
    const push = (value) => {
        if (value && !candidates.includes(value)) candidates.push(value);
    };
    push(env.GOODDY_CHROME_PATH);
    const roots = [env.PROGRAMFILES, env['PROGRAMFILES(X86)'], env.LOCALAPPDATA];
    for (const root of roots) {
        if (!root) continue;
        push(path.join(root, 'Google', 'Chrome', 'Application', 'chrome.exe'));
        push(path.join(root, 'Microsoft', 'Edge', 'Application', 'msedge.exe'));
        push(path.join(root, 'BraveSoftware', 'Brave-Browser', 'Application', 'brave.exe'));
    }
    return candidates;
}

function findChrome(env = process.env) {
    return chromeCandidates(env).find((candidate) => {
        try {
            return fs.existsSync(candidate);
        } catch {
            return false;
        }
    }) || '';
}

const versionCache = new Map();

/**
 * Headless Chrome advertises "HeadlessChrome" in its User-Agent, and Google AI
 * Mode refuses such a browser. The provider therefore reports the installed
 * Chrome version as an ordinary desktop Chrome while keeping the real engine.
 */
function chromeUserAgent(executable) {
    let version = versionCache.get(executable);
    if (version === undefined) {
        try {
            const output = execFileSync(executable, ['--version'], { encoding: 'utf8', timeout: 10000, windowsHide: true }).trim();
            version = /(\d+\.\d+\.\d+\.\d+)/.exec(output)?.[1] || '';
        } catch {
            version = '';
        }
        versionCache.set(executable, version);
    }
    const platform = process.platform === 'win32'
        ? 'Windows NT 10.0; Win64; x64'
        : process.platform === 'darwin'
            ? 'Macintosh; Intel Mac OS X 10_15_7'
            : 'X11; Linux x86_64';
    return 'Mozilla/5.0 (' + platform + ') AppleWebKit/537.36 (KHTML, like Gecko) Chrome/'
        + (version || '120.0.0.0') + ' Safari/537.36';
}

function desktopPort(home) {
    try {
        const value = fs.readFileSync(path.join(home, 'desktop', 'port'), 'utf8').trim();
        return /^\d+$/.test(value) ? value : '';
    } catch {
        return '';
    }
}

function desktopProfile(home) {
    return path.join(home, 'desktop', 'profiles', 'chrome');
}

function ownProfile(home) {
    return path.join(home, 'gooddy', 'chrome-profile');
}

function profileFor(config) {
    if (config.chromeProfile) return path.resolve(config.chromeProfile);
    const desktop = desktopProfile(config.home);
    try {
        if (fs.statSync(desktop).isDirectory()) return desktop;
    } catch {}
    return ownProfile(config.home);
}

/**
 * The profile a browser launched by gooddy-acp may use. It is never the Coddy
 * desktop profile: that window is the user's IDE, so the provider only shares
 * it when Coddy itself exposes it on the DevTools port (see ensureChrome).
 */
function launchProfile(config) {
    const profile = profileFor(config);
    if (path.resolve(profile) === path.resolve(desktopProfile(config.home))) {
        return ownProfile(config.home);
    }
    return profile;
}

function desktopUrl(home) {
    const port = desktopPort(home);
    return port ? 'http://127.0.0.1:' + port + '/desktop/' : '';
}

function normalizeCommandLine(value) {
    return String(value || '').toLowerCase().replace(/"/g, '');
}

function processesUsingProfile(profile) {
    if (process.platform !== 'win32') return [];
    const needle = '--user-data-dir=' + String(profile).toLowerCase();
    try {
        const script = "Get-CimInstance Win32_Process -Filter \"Name='chrome.exe' OR Name='msedge.exe' OR Name='brave.exe'\" | "
            + 'Select-Object ProcessId,CommandLine | ConvertTo-Json -Compress';
        const output = execFileSync('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', script], {
            encoding: 'utf8',
            timeout: 20000,
            windowsHide: true,
        }).trim();
        if (!output) return [];
        const parsed = JSON.parse(output);
        const rows = Array.isArray(parsed) ? parsed : [parsed];
        return rows
            .filter((row) => normalizeCommandLine(row.CommandLine).includes(needle))
            .map((row) => ({ pid: Number(row.ProcessId), commandLine: String(row.CommandLine || '') }))
            .filter((row) => Number.isInteger(row.pid) && row.pid > 0);
    } catch {
        return [];
    }
}

function isBrowserRoot(commandLine) {
    return !/--type=/.test(String(commandLine || ''));
}

function terminate(pid) {
    try {
        execFileSync('taskkill.exe', ['/PID', String(pid), '/T', '/F'], { stdio: 'ignore', timeout: 20000, windowsHide: true });
    } catch {
        try {
            process.kill(pid);
        } catch {}
    }
}

function launch(executable, args) {
    const child = spawn(executable, args, { detached: true, stdio: 'ignore', windowsHide: false });
    child.unref();
    return child;
}

/**
 * Builds the Chrome command line for the browser gooddy-acp starts itself.
 * It has no UI worth showing, so it always starts minimized on a blank page and
 * never opens the Coddy desktop window.
 */
function launchArgs({ port, profile, headless = false, userAgent = '' }) {
    const args = [
        '--remote-debugging-port=' + port,
        '--user-data-dir=' + profile,
        '--no-first-run',
        '--no-default-browser-check',
        // The model works while the window is minimized or absent; these flags
        // keep timers and the renderer running at full speed anyway.
        '--disable-background-timer-throttling',
        '--disable-backgrounding-occluded-windows',
        '--disable-renderer-backgrounding',
    ];
    if (headless) {
        // No window and no visible tab: the provider drives the page over
        // DevTools like an API. The UA override keeps Google AI Mode available.
        // A real window size matters: the default 800x600 headless viewport
        // squeezes the AI Mode composer and its send button to zero width.
        // Keep the page as light as possible: no images, no remote fonts, no
        // extensions, sync or background networking. The AI Mode UI itself is
        // DOM and inline SVG, so its controls and answers still render.
        args.push('--headless=new', '--window-size=1280,900', '--disable-gpu', '--hide-scrollbars',
            '--mute-audio', '--disable-blink-features=AutomationControlled',
            '--blink-settings=imagesEnabled=false', '--disable-remote-fonts',
            '--disable-extensions', '--disable-sync', '--disable-background-networking',
            '--disable-default-apps', '--no-pings', '--disable-component-update',
            '--disable-domain-reliability', '--metrics-recording-only',
            '--safebrowsing-disable-auto-update',
            '--disable-features=Translate,BackForwardCache,OptimizationHints,MediaRouter');
        if (userAgent) args.push('--user-agent=' + userAgent);
    } else {
        args.push('--start-minimized');
    }
    args.push('about:blank');
    return args;
}

async function waitForDevTools(port, timeoutMs, signal) {
    const deadline = Date.now() + timeoutMs;
    let lastError = null;
    while (Date.now() < deadline) {
        try {
            return await fetchDevToolsVersion('http://127.0.0.1:' + port + '/json/version');
        } catch (error) {
            lastError = error;
        }
        await sleep(250, signal);
    }
    throw lastError || new Error('Chrome DevTools did not answer on port ' + port);
}

/**
 * Makes sure a Chrome instance with the DevTools port is running and returns its
 * `/json/version` document. An already running Coddy desktop started through
 * bin/coddy-chrome-cdp.cmd is reused, so the Google session in its window is the
 * one the agent uses. Otherwise gooddy-acp starts its own minimized browser and
 * leaves the Coddy window alone.
 */
async function ensureChrome(config, signal) {
    if (config.cdpUrl) {
        return fetchDevToolsVersion(config.cdpUrl, 4000);
    }
    const port = config.cdpPort;
    const executable = config.chromePath || findChrome();
    if (!executable) {
        throw new Error('Chrome, Edge or Brave was not found. Set GOODDY_CHROME_PATH to the browser executable');
    }

    // Never launch the Coddy desktop window from the provider. A Coddy window
    // without a DevTools port cannot be driven over CDP anyway, and killing it
    // or reopening its profile would close the user's IDE.
    const profile = launchProfile(config);

    // Headless is the default: the page is driven over DevTools with no
    // visible window or tab. A visible browser on the port is never borrowed
    // in that mode, because attaching to it would put a real tab on screen.
    if (!config.headless) {
        try {
            return await fetchDevToolsVersion('http://127.0.0.1:' + port + '/json/version', 1500);
        } catch {}
    } else {
        try {
            const existing = await fetchDevToolsVersion('http://127.0.0.1:' + port + '/json/version', 1200);
            const headless = processesUsingProfile(profile)
                .filter(isBrowserRoot)
                .some((row) => /--headless(?:=|\s|$)/.test(row.commandLine));
            if (headless) return existing;
        } catch {}
    }

    const running = processesUsingProfile(profile).filter(isBrowserRoot);
    if (running.length) {
        const allHeadless = running.every((row) => /--headless(?:=|\s|$)/.test(row.commandLine));
        if (config.headless && !allHeadless) {
            throw new Error('The browser profile ' + profile + ' is already open in a visible browser. Close it, or set GOODDY_HEADLESS=false to use that window');
        }
        if (!config.chromeTakeover) {
            throw new Error('The browser profile ' + profile + ' is already open. Close that browser, or set GOODDY_CHROME_TAKEOVER=1 to let gooddy-acp reopen it with the DevTools port');
        }
        for (const row of running) terminate(row.pid);
        await sleep(1200, signal);
    }

    // In headless mode the DevTools port must be free, otherwise the new
    // process cannot bind and the provider would silently use a visible browser.
    let occupied = false;
    try {
        await fetchDevToolsVersion('http://127.0.0.1:' + port + '/json/version', 800);
        occupied = true;
    } catch {}
    if (occupied) {
        throw new Error('Port ' + port + ' is already used by another browser. Close it, or set GOODDY_CDP_PORT to a free port');
    }

    const child = launch(executable, launchArgs({
        port,
        profile,
        headless: config.headless,
        userAgent: config.headless ? chromeUserAgent(executable) : '',
    }));
    const version = await waitForDevTools(port, 25000, signal);
    return { ...version, launchedPid: child.pid || 0 };
}

module.exports = {
    ensureChrome,
    findChrome,
    chromeCandidates,
    launchArgs,
    profileFor,
    launchProfile,
    ownProfile,
    desktopProfile,
    desktopUrl,
    processesUsingProfile,
    terminate,
};
