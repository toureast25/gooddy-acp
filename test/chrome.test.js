const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { profileFor, launchProfile, ownProfile, desktopProfile, desktopUrl, findChrome, chromeCandidates, launchArgs } = require('../src/chrome');

function tempHome() {
    return fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-home-'));
}

test('detects the Coddy desktop Chrome profile when it exists', () => {
    const home = tempHome();
    const own = profileFor({ home, chromeProfile: '' });
    assert.equal(own, path.join(home, 'gooddy', 'chrome-profile'));
    fs.mkdirSync(desktopProfile(home), { recursive: true });
    assert.equal(profileFor({ home, chromeProfile: '' }), desktopProfile(home));
    assert.equal(profileFor({ home, chromeProfile: 'C:/custom' }), path.resolve('C:/custom'));
});

test('reads the loopback address coddy desktop remembered', () => {
    const home = tempHome();
    assert.equal(desktopUrl(home), '');
    fs.mkdirSync(path.join(home, 'desktop'), { recursive: true });
    fs.writeFileSync(path.join(home, 'desktop', 'port'), '64974\n');
    assert.equal(desktopUrl(home), 'http://127.0.0.1:64974/desktop/');
});

test('never launches a browser on the Coddy desktop profile', () => {
    const home = tempHome();
    fs.mkdirSync(desktopProfile(home), { recursive: true });
    assert.equal(profileFor({ home, chromeProfile: '' }), desktopProfile(home));
    assert.equal(launchProfile({ home, chromeProfile: '' }), ownProfile(home));
    assert.equal(launchProfile({ home, chromeProfile: 'C:/custom' }), path.resolve('C:/custom'));
});

test('starts a Google-only browser minimized on a blank page', () => {
    const args = launchArgs({ port: 9222, profile: 'C:/profile' });
    assert.ok(args.includes('--start-minimized'));
    assert.ok(args.includes('about:blank'));
    assert.equal(args.some((arg) => arg.startsWith('--app=')), false);
    assert.ok(args.includes('--remote-debugging-port=9222'));
    assert.ok(args.includes('--user-data-dir=C:/profile'));
    assert.ok(args.includes('--disable-background-timer-throttling'));
});

test('runs headless with a desktop Chrome User-Agent and no visible window', () => {
    const args = launchArgs({ port: 9223, profile: 'C:/profile', headless: true, userAgent: 'Mozilla/5.0 Chrome/158.0.0.0' });
    assert.ok(args.includes('--headless=new'));
    assert.ok(args.includes('--disable-gpu'));
    assert.ok(args.includes('--disable-blink-features=AutomationControlled'));
    assert.ok(args.includes('--blink-settings=imagesEnabled=false'));
    assert.ok(args.includes('--disable-remote-fonts'));
    assert.ok(args.includes('--user-agent=Mozilla/5.0 Chrome/158.0.0.0'));
    assert.equal(args.includes('--start-minimized'), false);
    assert.ok(args.includes('about:blank'));
});

test('keeps a separate profile for Google when the Coddy desktop owns its own', () => {
    const home = tempHome();
    assert.equal(ownProfile(home), path.join(home, 'gooddy', 'chrome-profile'));
    assert.notEqual(ownProfile(home), desktopProfile(home));
});

test('prefers an explicit browser path and keeps the known candidates', () => {
    const home = tempHome();
    const executable = path.join(home, 'chrome.exe');
    fs.writeFileSync(executable, '');
    assert.equal(findChrome({ GOODDY_CHROME_PATH: executable }), executable);
    const candidates = chromeCandidates({ PROGRAMFILES: 'C:/Program Files' });
    assert.ok(candidates.includes(path.join('C:/Program Files', 'Google', 'Chrome', 'Application', 'chrome.exe')));
    assert.equal(findChrome({ GOODDY_CHROME_PATH: path.join(home, 'missing.exe') }), '');
});
