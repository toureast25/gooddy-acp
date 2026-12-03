const test = require('node:test');
const assert = require('node:assert/strict');
const {
    listCoddySessions,
    pickParentSession,
    resolveParentSessionId,
} = require('../src/session-resolver');

const now = Date.parse('2026-12-02T12:00:00.000Z');

function row(id, overrides = {}) {
    return {
        id,
        model: 'gooddy/google-ai-mode',
        turnActive: false,
        updatedAt: new Date(now - 60_000).toISOString(),
        ...overrides,
    };
}

test('pickParentSession prefers an active turn over a newer idle chat', () => {
    const rows = [
        row('sess_new', { updatedAt: new Date(now).toISOString() }),
        row('sess_active', { turnActive: true, updatedAt: new Date(now - 120_000).toISOString() }),
    ];
    assert.equal(pickParentSession(rows, { now }), 'sess_active');
});

test('pickParentSession prefers the gooddy model among active chats', () => {
    const rows = [
        row('sess_other', { turnActive: true, model: 'qoder/HungerG', updatedAt: new Date(now).toISOString() }),
        row('sess_gooddy', { turnActive: true, updatedAt: new Date(now - 60_000).toISOString() }),
    ];
    assert.equal(pickParentSession(rows, { now }), 'sess_gooddy');
});

test('pickParentSession accepts a recently updated chat when no turn is active', () => {
    const rows = [row('sess_recent', { updatedAt: new Date(now - 60_000).toISOString() })];
    assert.equal(pickParentSession(rows, { now }), 'sess_recent');
});

test('pickParentSession refuses a stale chat so an old plan is not edited', () => {
    const rows = [row('sess_stale', { updatedAt: new Date(now - 60 * 60_000).toISOString() })];
    assert.equal(pickParentSession(rows, { now }), '');
});

test('pickParentSession ignores rows without a safe session id', () => {
    assert.equal(pickParentSession([row('../../escape', { turnActive: true })], { now }), '');
    assert.equal(pickParentSession([], { now }), '');
});

test('resolveParentSessionId keeps an id Coddy already passed', async () => {
    let called = 0;
    const session = { parentSessionId: 'sess_known' };
    const id = await resolveParentSessionId({ baseUrl: 'http://127.0.0.1:12345' }, session, {
        fetch: async () => { called++; throw new Error('must not be called'); },
    });
    assert.equal(id, 'sess_known');
    assert.equal(called, 0);
});

test('resolveParentSessionId reads the active workspace session from the Coddy API', async () => {
    const previous = process.env.CODDY_SESSION_ID;
    delete process.env.CODDY_SESSION_ID;
    let requested = '';
    const session = { cwd: 'C:\\work\\demo' };
    try {
        const id = await resolveParentSessionId({ baseUrl: 'http://127.0.0.1:12345', token: 'tok' }, session, {
            now,
            fetch: async (url, options) => {
                requested = String(url);
                assert.equal(options.headers.authorization, 'Bearer tok');
                return {
                    ok: true,
                    async json() {
                        return {
                            sessions: [
                                row('sess_idle', { updatedAt: new Date(now).toISOString() }),
                                row('sess_active', { turnActive: true }),
                            ],
                        };
                    },
                };
            },
        });
        assert.equal(id, 'sess_active');
        assert.equal(session.parentSessionId, 'sess_active');
        assert.match(requested, /\/coddy\/sessions\?/);
        assert.match(requested, /cwd=C%3A%5Cwork%5Cdemo/);
        assert.match(requested, /include_activity=true/);
    } finally {
        if (previous === undefined) delete process.env.CODDY_SESSION_ID;
        else process.env.CODDY_SESSION_ID = previous;
    }
});

test('listCoddySessions reports an HTTP failure instead of inventing an id', async () => {
    await assert.rejects(
        listCoddySessions({ baseUrl: 'http://127.0.0.1:12345' }, 'C:\\work', {
            fetch: async () => ({ ok: false, status: 500 }),
        }),
        /HTTP 500/,
    );
});
