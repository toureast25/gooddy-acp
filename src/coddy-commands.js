function abortError() {
    return Object.assign(new Error('Operation cancelled'), { name: 'AbortError' });
}

function sleep(ms, signal) {
    if (signal?.aborted) return Promise.reject(abortError());
    return new Promise((resolve, reject) => {
        const timer = setTimeout(resolve, ms);
        signal?.addEventListener('abort', () => {
            clearTimeout(timer);
            reject(abortError());
        }, { once: true });
    });
}

function errorMessage(payload, fallback) {
    return payload?.error?.message || payload?.error || payload?.message || fallback;
}

function clone(value) {
    return JSON.parse(JSON.stringify(value));
}

function resolveSchema(document, schema, seen = new Set()) {
    if (!schema || typeof schema !== 'object') return { type: 'object' };
    if (schema.$ref) {
        const ref = schema.$ref;
        if (!ref.startsWith('#/') || seen.has(ref)) return {};
        seen.add(ref);
        let target = document;
        for (const part of ref.slice(2).split('/')) target = target?.[part.replace(/~1/g, '/').replace(/~0/g, '~')];
        return resolveSchema(document, target, seen);
    }
    const result = clone(schema);
    if (result.properties) {
        for (const [key, value] of Object.entries(result.properties)) result.properties[key] = resolveSchema(document, value, seen);
    }
    if (result.items) result.items = resolveSchema(document, result.items, seen);
    for (const key of ['anyOf', 'oneOf', 'allOf']) {
        if (Array.isArray(result[key])) result[key] = result[key].map((value) => resolveSchema(document, value, seen));
    }
    return result;
}

function operationSchema(document, path, method, operation) {
    const properties = {};
    const required = [];
    for (const parameter of operation.parameters || []) {
        if (parameter.in === 'header') continue;
        const schema = resolveSchema(document, parameter.schema || {});
        properties[parameter.name] = {
            ...schema,
            description: parameter.description || schema.description || (parameter.in + ' parameter'),
        };
        if (parameter.required) required.push(parameter.name);
    }
    const content = operation.requestBody?.content?.['application/json'];
    if (content?.schema) {
        const body = resolveSchema(document, content.schema);
        for (const [key, schema] of Object.entries(body.properties || {})) properties[key] = schema;
        for (const key of body.required || []) if (!required.includes(key)) required.push(key);
    }
    return {
        type: 'object',
        properties,
        required,
        additionalProperties: false,
    };
}

function operationId(method, path) {
    return 'coddy_api:' + method.toUpperCase() + ':' + path;
}

function schedulerOperation(path) {
    return /^\/coddy\/scheduler\/jobs(?:\/|$)/.test(path);
}

function discoverableOperation(path, method) {
    if (path === '/coddy/subagents') return method === 'get';
    // Scheduler operations are filtered in discover(): the create operation is
    // parsed even when the scheduler is disabled because the immediate
    // coddy_agent tools are built from it, but no raw scheduler tool is shown
    // unless the user explicitly enables the scheduler.
    if (schedulerOperation(path)) {
        if (path === '/coddy/scheduler/jobs') return ['get', 'post'].includes(method);
        if (path === '/coddy/scheduler/jobs/{job_id}') return ['get', 'put', 'patch', 'delete'].includes(method);
        if (/^\/coddy\/scheduler\/jobs\/\{job_id\}\/(?:run|runs|cancel|pause|resume)$/.test(path)) {
            return method === (path.endsWith('/runs') ? 'get' : 'post');
        }
        return false;
    }
    return /^\/coddy\/sessions\/\{id\}\/(?:messages|tool-calls|background-tasks|activity|goal|plans|queue|compact|workspace|changes)(?:\/[A-Za-z0-9_{}-]+)?$/.test(path);
}

function parentScopedPath(path) {
    return /^\/coddy\/sessions\/\{id\}\/(?:workspace|changes|goal|plans|queue|compact)(?:\/|$)/.test(path);
}

function operationParameters(item, operation) {
    const parameters = [...(item.parameters || [])];
    for (const parameter of operation.parameters || []) {
        const index = parameters.findIndex((entry) => entry.in === parameter.in && entry.name === parameter.name);
        if (index < 0) parameters.push(parameter);
        else parameters[index] = parameter;
    }
    return parameters;
}

class CoddyCommands {
    constructor(config, dependencies = {}) {
        this.config = config;
        this.fetch = dependencies.fetch || globalThis.fetch;
        this.sleep = dependencies.sleep || sleep;
        this.randomBytes = dependencies.randomBytes || require('crypto').randomBytes;
        this.log = dependencies.log || (() => {});
        this.parentSessionId = dependencies.parentSessionId || process.env.CODDY_SESSION_ID || '';
        this.cache = null;
        this.cacheKey = '';
        this.cacheAt = 0;
        this.cacheMs = dependencies.cacheMs ?? 60000;
    }

    headers(extra = {}) {
        const headers = {
            'Content-Type': 'application/json',
            ...(this.config.token ? { Authorization: 'Bearer ' + this.config.token } : {}),
            ...(this.parentSessionId ? { 'X-Coddy-Session-ID': this.parentSessionId } : {}),
            ...extra,
        };
        for (const [name, value] of Object.entries(headers)) if (value === null) delete headers[name];
        return headers;
    }

    async request(path, options = {}, signal) {
        if (signal?.aborted) throw abortError();
        let response;
        try {
            response = await this.fetch(this.config.baseUrl + path, {
                ...options,
                headers: this.headers(options.headers),
                signal,
            });
        } catch (error) {
            if (signal?.aborted || error?.name === 'AbortError') throw abortError();
            throw new Error('Coddy is unavailable at ' + this.config.baseUrl + ': ' + error.message);
        }
        const text = await response.text();
        let payload = null;
        try { payload = text ? JSON.parse(text) : {}; } catch {}
        if (!response.ok) {
            throw new Error('Coddy ' + path + ' failed (' + response.status + '): ' + errorMessage(payload, text || response.statusText));
        }
        return payload || {};
    }

    async subagents(session, signal) {
        const query = new URLSearchParams({ cwd: session.cwd });
        const result = await this.request('/coddy/subagents?' + query, {}, signal);
        return (result.items || []).filter((entry) => !entry.hidden && entry.trusted !== false && !entry.needs_approval);
    }

    async discover(session, signal) {
        const key = this.config.baseUrl + '\n' + session.cwd;
        if (this.cache && this.cacheKey === key && Date.now() - this.cacheAt < this.cacheMs) return this.cache;
        const [document, agents] = await Promise.all([
            this.request('/openapi.json', {}, signal),
            this.subagents(session, signal).catch((error) => {
                this.log('Coddy subagent discovery failed: ' + error.message);
                return [];
            }),
        ]);
        const tools = [];
        let createOperation = null;
        for (const path of Object.keys(document.paths || {}).sort()) {
            const item = document.paths[path];
            for (const method of Object.keys(item).sort()) {
                const operation = item[method];
                if (!['get', 'post', 'put', 'patch', 'delete'].includes(method) || !operation || !discoverableOperation(path, method)) continue;
                const isScheduler = schedulerOperation(path);
                const isCreate = method === 'post' && path === '/coddy/scheduler/jobs';
                // The raw scheduler is opt-in: by default the model sees only
                // immediate tools and cannot create, run or list scheduled jobs.
                if (isScheduler && !isCreate && !this.config.coddyScheduler) continue;
                const parameters = operationParameters(item, operation);
                const inputSchema = operationSchema(document, path, method, { ...operation, parameters });
                if (parentScopedPath(path)) {
                    delete inputSchema.properties.id;
                    inputSchema.required = inputSchema.required.filter((name) => name !== 'id');
                }
                if (isCreate) {
                    if (inputSchema.properties.agent && agents.length) inputSchema.properties.agent.enum = agents.map((entry) => entry.name);
                    if (inputSchema.properties.cwd) inputSchema.properties.cwd.description = 'Workspace for the native agent. Defaults to the current Coddy session workspace.';
                    if (inputSchema.properties.model) inputSchema.properties.model.description = 'Coddy model profile for the delegated agent turn; defaults to the native agent profile.';
                    if (inputSchema.properties.permission_mode) {
                        inputSchema.properties.permission_mode.description = 'ask and accept_edits keep Coddy permission checks; bypass disables them and must be explicitly chosen by the user.';
                    }
                    if (inputSchema.properties.body) {
                        inputSchema.properties.body.description = 'Task instruction for Coddy native tools and MCP. gooddy-acp adds callback delivery to the bound Google dialogue when the job runs.';
                    }
                    createOperation = {
                        operation: { method, path, parameters, requestBody: operation.requestBody },
                        inputSchema,
                        summary: operation.summary,
                    };
                    // Only the immediate coddy_agent tools are exposed by
                    // default; the raw create-job tool stays hidden.
                    if (!this.config.coddyScheduler) continue;
                }
                tools.push({
                    id: operationId(method, path),
                    operation: { method, path, parameters, requestBody: operation.requestBody },
                    tool: {
                        name: operationId(method, path),
                        description: isCreate
                            ? (operation.summary || 'Create scheduler job') + '. Schedules a recurring or delayed Coddy job. For an immediate task call coddy_agent:<agent> instead: it creates, runs and waits for the job itself.'
                            : [operation.summary, operation.description].filter(Boolean).join('. ') || (method.toUpperCase() + ' ' + path),
                        inputSchema,
                    },
                });
            }
        }
        if (createOperation) {
            for (const agent of agents) {
                const inputSchema = {
                    type: 'object',
                    properties: {
                        description: { type: 'string', description: 'Short title for the delegated task.' },
                        body: { type: 'string', description: 'Complete instruction for the native Coddy agent. It runs immediately and returns the final transcript.' },
                    },
                    required: ['body'],
                    additionalProperties: false,
                };
                const nativeTools = Array.isArray(agent.tools) ? agent.tools.join(', ') : 'the agent default tool set';
                tools.push({
                    id: 'coddy_agent:' + agent.name,
                    operation: { ...createOperation.operation, agent: agent.name },
                    tool: {
                        name: 'coddy_agent:' + agent.name,
                        description: [
                            createOperation.summary || 'Delegate a task to a live Coddy subagent',
                            agent.description || '',
                            'Current tools: ' + nativeTools + '.',
                            'Runs the task immediately in the current workspace and returns the final transcript. Do not schedule it.',
                        ].filter(Boolean).join(' '),
                        inputSchema,
                    },
                });
            }
        }
        this.cache = tools;
        this.cacheKey = key;
        this.cacheAt = Date.now();
        return tools;
    }

    async sessionContext(session, signal) {
        if (!this.parentSessionId) return {};
        const query = new URLSearchParams({ limit: '1' });
        const payload = await this.request('/coddy/sessions/' + encodeURIComponent(this.parentSessionId) + '/messages?' + query, {}, signal);
        return {
            parentSessionId: this.parentSessionId,
            goal: payload.goal || null,
            todoPlan: Array.isArray(payload.todoPlan) ? payload.todoPlan : [],
        };
    }

    callbackInstruction(session) {
        const url = session.dialogueUrl || session.savedUrl;
        if (!url) return 'No Google dialogue is bound to the parent session. Leave the result in this run transcript.';
        return [
            'gooddy callback delivery:',
            'After completing the task, deliver a concise result to this exact already-bound Google AI Mode dialogue:',
            url,
            'Use Coddy Browser programmatically to open it, verify that the previous AI Mode answer is visible, then submit only the callback result. Never mix dialogue contexts. If Browser cannot deliver it, leave the result in this run transcript and state the blocker.',
        ].join('\n');
    }

    async waitForRun(start, jobId, scope, signal) {
        const terminal = new Set(['succeeded', 'failed', 'timed_out', 'stopped', 'orphaned', 'cancelled']);
        const deadline = Date.now() + (Number(this.config.nativeTaskTimeoutMs) || 600000);
        let latest = start;
        while (Date.now() < deadline) {
            if (signal?.aborted) throw abortError();
            const query = new URLSearchParams({ scope: scope || 'user', limit: '1' });
            const payload = await this.request('/coddy/scheduler/jobs/' + encodeURIComponent(jobId) + '/runs?' + query, {}, signal);
            latest = payload.runs?.[0] || latest;
            if (latest && !latest.running && terminal.has(latest.status)) break;
            await this.sleep(1000, signal);
        }
        if (!latest || latest.running || !terminal.has(latest.status)) {
            const limit = Number(this.config.nativeTaskTimeoutMs) || 600000;
            throw new Error('Coddy native task ' + jobId + ' is still running after ' + Math.round(limit / 1000) + ' s. It may still finish in Coddy; check its task row and retry with a narrower task.');
        }
        let answer = '';
        const failedToolCalls = [];
        if (latest.session_id) {
            const query = new URLSearchParams({ limit: '5' });
            const transcript = await this.request(
                '/coddy/sessions/' + encodeURIComponent(latest.session_id) + '/messages?' + query,
                { headers: { 'X-Coddy-Session-ID': null } },
                signal
            );
            const messages = Array.isArray(transcript.messages) ? transcript.messages : [];
            answer = String(messages.at(-1)?.content || '');
            for (const message of messages) {
                for (const call of message.agent_tools || []) {
                    if (call.status === 'failed') failedToolCalls.push({
                        name: call.tool_name || call.title,
                        output: String(call.output || '').slice(0, 2000),
                    });
                }
            }
        }
        return {
            ok: latest.status === 'succeeded',
            text: JSON.stringify({
                jobId,
                status: latest.status,
                sessionId: latest.session_id || null,
                answer,
                failedToolCalls,
            }, null, 2),
        };
    }

    async execute(operation, session, args, signal) {
        const values = { ...args };
        if (operation.method === 'post' && operation.path === '/coddy/scheduler/jobs') {
            values.cwd ||= session.cwd;
            values.mode ||= 'agent';
            values.model ||= 'agent';
            values.permission_mode ||= 'accept_edits';
            values.paused ??= false;
            values.scope ||= 'user';
            if (operation.agent) values.agent = operation.agent;
            if (!values.job_id) values.job_id = 'gooddy_' + Date.now() + '_' + this.randomBytes(4).toString('hex');
            if (!operation.agent) values.body = String(values.body || '').trim() + '\n\n' + this.callbackInstruction(session);
        }
        if (operation.agent) {
            // coddy_agent:<name> is immediate by contract. The model must not be
            // able to name the job, schedule it for later or reuse another run.
            // February 31 never occurs, so even a crash before the cleanup
            // below cannot turn this temporary transport job into a real run.
            values.job_id = 'gooddy_' + Date.now() + '_' + this.randomBytes(4).toString('hex');
            values.schedule = '0 0 31 2 *';
            values.scope = 'user';
            values.permission_mode = 'accept_edits';
            values.cwd = session.cwd;
            values.mode = 'agent';
            values.model = 'agent';
            values.paused = false;
            values.agent = operation.agent;
        }
        const isRun = operation.method === 'post' && operation.path === '/coddy/scheduler/jobs/{job_id}/run';
        const runJobId = isRun ? values.job_id : '';
        const runScope = isRun ? values.scope || 'user' : 'user';
        const pathParameters = new Map(operation.parameters.filter((parameter) => parameter.in === 'path').map((parameter) => [parameter.name, parameter]));
        if (parentScopedPath(operation.path)) {
            if (!this.parentSessionId) throw new Error('Coddy did not provide the parent session id for this session-scoped operation');
            values.id = this.parentSessionId;
        }
        const queryParameters = new Map(operation.parameters.filter((parameter) => parameter.in === 'query').map((parameter) => [parameter.name, parameter]));
        const bodyContent = operation.requestBody;
        let path = operation.path;
        for (const [name] of pathParameters) {
            const value = values[name];
            if (value === undefined || value === null || value === '') throw new Error('Missing Coddy path parameter: ' + name);
            path = path.replace('{' + name + '}', encodeURIComponent(String(value)));
            delete values[name];
        }
        const query = new URLSearchParams();
        for (const [name, parameter] of queryParameters) {
            const value = values[name];
            if (Array.isArray(value)) {
                if (parameter.explode === false) query.set(name, value.join(','));
                else for (const item of value) query.append(name, String(item));
            } else if (value !== undefined && value !== null && value !== '') {
                query.set(name, String(value));
            }
            delete values[name];
        }
        const options = { method: operation.method.toUpperCase() };
        if (['post', 'put', 'patch', 'delete'].includes(operation.method) && bodyContent && Object.keys(values).length) {
            options.body = JSON.stringify(values);
        }
        const suffix = query.size ? '?' + query : '';
        const result = await this.request(path + suffix, options, signal);
        if (isRun) return this.waitForRun(result, runJobId, runScope, signal);
        if (operation.agent && operation.method === 'post' && operation.path === '/coddy/scheduler/jobs') {
            const jobId = result.job_id || values.job_id;
            const scope = values.scope || 'user';
            try {
                const start = await this.request('/coddy/scheduler/jobs/' + encodeURIComponent(jobId) + '/run', { method: 'POST' }, signal);
                return await this.waitForRun(start, jobId, scope, signal);
            } finally {
                // The scheduler is only the transport for an immediate agent
                // turn. Delete the temporary job so no recurring or delayed
                // task is left behind in the Coddy scheduler.
                await this.request(
                    '/coddy/scheduler/jobs/' + encodeURIComponent(jobId) + '?scope=' + encodeURIComponent(scope),
                    { method: 'DELETE' }
                ).catch(() => {});
            }
        }
        return { ok: true, text: JSON.stringify(result, null, 2) };
    }
}

module.exports = { CoddyCommands, operationId };
