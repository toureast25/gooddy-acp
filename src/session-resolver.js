// Coddy starts an ACP provider without telling it the Coddy session id: the
// session/new request carries only the workspace and MCP servers, and
// CODDY_SESSION_ID is empty. Tools that need the Coddy session bundle (the plan
// tool reads ${CODDY_HOME}/sessions/<id>/plans) therefore resolve the id from
// Coddy's local HTTP API by workspace. The parent session of the prompt that is
// running is the one with turnActive set; the model name only breaks ties so an
// unrelated active chat in the same folder cannot win.

const DEFAULT_RECENT_MS = 5 * 60 * 1000;

function updatedAtMs(row) {
    const value = Date.parse(String(row?.updatedAt || ''));
    return Number.isFinite(value) ? value : 0;
}

function isGooddyModel(row) {
    return /^gooddy\//i.test(String(row?.model || ''));
}

function sortNewest(rows) {
    return [...rows].sort((left, right) => updatedAtMs(right) - updatedAtMs(left)
        || String(left?.id || '').localeCompare(String(right?.id || '')));
}

// Pick the most likely parent row. An active turn is authoritative; without
// one, only a row updated moments ago is accepted, because an old chat's plan
// must not be edited by accident.
function pickParentSession(rows, options = {}) {
    const now = options.now ?? Date.now();
    const recentMs = options.recentMs ?? DEFAULT_RECENT_MS;
    const valid = (Array.isArray(rows) ? rows : []).filter((row) => /^[A-Za-z0-9_-]+$/.test(String(row?.id || '')));
    if (!valid.length) return '';
    const active = sortNewest(valid.filter((row) => row.turnActive === true));
    if (active.length) {
        const gooddy = active.filter(isGooddyModel);
        return String((gooddy[0] || active[0]).id);
    }
    const recent = sortNewest(valid.filter((row) => now - updatedAtMs(row) <= recentMs));
    if (!recent.length) return '';
    const gooddy = recent.filter(isGooddyModel);
    return String((gooddy[0] || recent[0]).id);
}

async function listCoddySessions(config, cwd, options = {}) {
    const fetchImpl = options.fetch || globalThis.fetch;
    if (typeof fetchImpl !== 'function') throw new Error('fetch is unavailable');
    const base = String(config?.baseUrl || '').trim().replace(/\/+$/, '');
    if (!base) throw new Error('Coddy URL is not configured');
    const url = new URL(base + '/coddy/sessions');
    url.searchParams.set('cwd', String(cwd || process.cwd()));
    url.searchParams.set('limit', String(options.limit || 20));
    url.searchParams.set('include_activity', 'true');
    url.searchParams.set('include_print', 'true');
    url.searchParams.set('include_stats', 'true');
    url.searchParams.set('sort', 'updated');
    url.searchParams.set('order', 'desc');
    const headers = { accept: 'application/json' };
    if (config.token) headers.authorization = 'Bearer ' + config.token;
    const response = await fetchImpl(url, { headers, signal: options.signal });
    if (!response.ok) throw new Error('Coddy session list failed with HTTP ' + response.status);
    const payload = await response.json();
    return Array.isArray(payload?.sessions) ? payload.sessions : [];
}

// Fills session.parentSessionId once and reuses it. A stored id (or the
// provider environment) always wins, so the API is a fallback and never
// overrides a value Coddy did pass.
async function resolveParentSessionId(config, session, options = {}) {
    if (session?.parentSessionId) return session.parentSessionId;
    const envId = String(process.env.CODDY_SESSION_ID || '').trim();
    if (envId) {
        session.parentSessionId = envId;
        return envId;
    }
    const rows = await listCoddySessions(config, session?.cwd || process.cwd(), options);
    const id = pickParentSession(rows, options);
    if (id && session) session.parentSessionId = id;
    return id;
}

module.exports = {
    DEFAULT_RECENT_MS,
    listCoddySessions,
    pickParentSession,
    resolveParentSessionId,
};
