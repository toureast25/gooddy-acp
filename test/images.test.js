const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { ImageServer, imageMarkdown, storeDirectory } = require('../src/images');

test('serves a published picture over loopback HTTP and keeps it on disk', async (t) => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-images-test-'));
    t.after(() => fs.rmSync(home, { recursive: true, force: true }));
    const server = new ImageServer(home);
    t.after(() => server.close());
    const bytes = Buffer.from('picture-bytes');
    const url = await server.publish(bytes, 'image/png');
    assert.match(url, /^http:\/\/127\.0\.0\.1:\d+\/gooddy-images\/[a-f0-9]{32}\.png$/);
    const response = await fetch(url);
    assert.equal(response.status, 200);
    assert.equal(response.headers.get('content-type'), 'image/png');
    assert.equal(Buffer.from(await response.arrayBuffer()).toString(), 'picture-bytes');
    assert.equal(fs.readFileSync(path.join(storeDirectory(home), path.basename(new URL(url).pathname))).toString(), 'picture-bytes');
});

test('refuses paths outside the store and unknown names', async (t) => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-images-test-'));
    t.after(() => fs.rmSync(home, { recursive: true, force: true }));
    const server = new ImageServer(home);
    t.after(() => server.close());
    await server.publish(Buffer.from('x'), 'image/jpeg');
    for (const bad of ['/gooddy-images/../secret.txt', '/gooddy-images/00000000000000000000000000000000.png', '/other/file.jpg']) {
        const response = await fetch(server.url + bad);
        assert.equal(response.status, 404, bad);
    }
});

test('Markdown image alt text cannot break the link', () => {
    assert.equal(imageMarkdown('http://127.0.0.1:1/x.png', 'a [b] c'), '![a b c](http://127.0.0.1:1/x.png)');
    assert.equal(imageMarkdown('http://127.0.0.1:1/x.png', ''), '![Изображение от Google AI](http://127.0.0.1:1/x.png)');
});
