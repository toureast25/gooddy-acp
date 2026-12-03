const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { createPlanTools, plansRoot } = require('../src/plan-tools');

function setup() {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-plan-'));
    const session = { id: 'gooddy_test', parentSessionId: 'sess_test' };
    const config = { home };
    const [entry] = createPlanTools(session, config);
    return { home, session, config, entry, root: plansRoot(config, 'sess_test') };
}

test('plan tool lists, writes, reads, appends and deletes a plan file', async () => {
    const { entry, root } = setup();
    assert.match(await entry.handler({ action: 'list' }), /No plans yet/);

    assert.match(await entry.handler({ action: 'write', name: 'roadmap', content: '# Roadmap\n\n- first\n' }), /Updated plan "roadmap"/);
    const file = path.join(root, 'roadmap.plan.md');
    assert.equal(fs.readFileSync(file, 'utf8'), '# Roadmap\n\n- first\n');

    assert.match(await entry.handler({ action: 'list' }), /roadmap\.plan\.md/);
    const read = await entry.handler({ action: 'read', name: 'roadmap.plan.md' });
    assert.match(read, /^\[plan:roadmap\.plan\.md\]/);
    assert.match(read, /- first/);

    await entry.handler({ action: 'append', name: 'roadmap', content: '- second' });
    assert.equal(fs.readFileSync(file, 'utf8'), '# Roadmap\n\n- first\n- second\n');

    await entry.handler({ action: 'delete', name: 'roadmap' });
    assert.equal(fs.existsSync(file), false);
});

test('plan tool keeps plan names inside the session plans folder', async () => {
    const { entry } = setup();
    await assert.rejects(entry.handler({ action: 'read', name: '../escape' }), /not a path/);
    await assert.rejects(entry.handler({ action: 'write', name: 'a/b', content: 'x' }), /not a path/);
    await assert.rejects(entry.handler({ action: 'write', name: 'empty', content: '   ' }), /content is required/);
    await assert.rejects(entry.handler({ action: 'bogus', name: 'x' }), /unknown plan action/);
});

test('plan tool reports unavailable plans when the Coddy session id is missing', async () => {
    const [entry] = createPlanTools({ id: 'gooddy', parentSessionId: '' }, { home: os.tmpdir() });
    assert.match(await entry.handler({ action: 'list' }), /no Coddy parent session id/);
    await assert.rejects(entry.handler({ action: 'read', name: 'roadmap' }), /no Coddy parent session id/);
});

test('plan tool resolves the Coddy session id on first use and remembers it', async () => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'gooddy-plan-'));
    const session = { id: 'gooddy_test', parentSessionId: '', cwd: 'C:\\work' };
    let calls = 0;
    const [entry] = createPlanTools(session, { home }, {
        resolveSessionId: async () => {
            calls++;
            return 'sess_found';
        },
    });
    const root = plansRoot({ home }, 'sess_found');
    assert.match(await entry.handler({ action: 'write', name: 'roadmap', content: '# Plan\n' }), /Updated plan "roadmap"/);
    assert.equal(fs.readFileSync(path.join(root, 'roadmap.plan.md'), 'utf8'), '# Plan\n');
    assert.equal(calls, 1);
    assert.equal(session.parentSessionId, 'sess_found');
    assert.match(await entry.handler({ action: 'list' }), /roadmap\.plan\.md/);
    assert.equal(calls, 1);
});
