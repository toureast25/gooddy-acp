const crypto = require('crypto');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { RpcError } = require('./rpc');
const { McpManager, loadMcpConfigs } = require('./mcp');
const { parseToolCalls, validateToolArguments, ToolBlockFilter } = require('./tools');
const { estimateTokens, shouldCompact, compactionPrompt, handoffPrompt } = require('./compaction');
const { parsePrompt } = require('./attachments');
const { CoddyCommands } = require('./coddy-commands');
const { createBasicTools } = require('./basic-tools');
const { createMemoryTools } = require('./memory-tools');
const { createPlanTools } = require('./plan-tools');
const { resolveParentSessionId } = require('./session-resolver');
const { createQuestionTools } = require('./question-tools');
const { AnswerArtifactFilter } = require('./answer-filter');
const { readModeConfig, matchesTool, matchesMcpTool } = require('./mode-tools');
const { attachment, buildContextAttachments, buildToolResultsAttachment } = require('./context');
const { readPrompts, renderPrompt } = require('./prompts');
const { splitHistoryPrompt } = require('./history');
const { ImageServer, imageMarkdown } = require('./images');
const { findChatId, loadChatDialogue, saveChatDialogue } = require('./chat-sessions');

function configOptions(session) {
    return [
        {
            id: 'model', name: 'Model', category: 'model', type: 'select',
            currentValue: 'google-ai-mode',
            options: [{ value: 'google-ai-mode', name: 'Google AI Mode' }],
        },
        {
            id: 'mode', name: 'Session mode', category: 'mode', type: 'select',
            currentValue: session.mode,
            options: [
                { value: 'agent', name: 'Agent' },
                { value: 'plan', name: 'Plan' },
                { value: 'ask', name: 'Ask' },
            ],
        },
    ];
}

function availableCommands(config) {
    const commands = [{
        name: 'sessions',
        description: 'List saved Coddy-to-Google dialogue bindings',
    }];
    if (config.compactEnabled) commands.push({
        name: 'compact',
        description: 'Summarize the current dialogue with Coddy\'s instruction and continue in a new Google AI Mode dialogue',
    });
    return commands;
}

function toolKind(id) {
    if (/run|exec|command|shell|terminal/i.test(id)) return 'execute';
    if (/write|edit|patch|apply|delete|remove/i.test(id)) return 'edit';
    if (/read|list|get|search|grep|find|fetch/i.test(id)) return 'read';
    return 'other';
}

function permissionOutcome(response) {
    const outcome = response?.outcome;
    if (outcome?.outcome !== 'selected') return '';
    return String(outcome.optionId || '');
}

function grantKey(id, args) {
    return id + '\n' + crypto.createHash('sha256').update(JSON.stringify(args || {})).digest('hex');
}

function inlineToolResults(results, round, budget, prompts) {
    // Fallback when the results file cannot be attached: put compact results
    // straight into the prompt. Returns '' when they do not fit the limit.
    const payload = JSON.stringify(results.map((result) => ({
        tool: result.call.id,
        ok: result.ok,
        result: result.output,
    })));
    const text = renderPrompt(prompts.inlineToolResults, {
        round,
        payload,
        instructions: prompts.inlineToolResultsInstructions,
    });
    return text.length <= budget ? text : '';
}

// inlineResults repeats the tool results in a short form for the follow-up
// prompt. Keeping them in the prompt itself means the round does not depend on
// the attachment surviving Google's upload step.
function inlineResults(results) {
    return (results || []).map((result) => {
        let text = String(result.output || '');
        if (!result.ok && !/^Error:/i.test(text)) text = 'Error: ' + text;
        text = text.replace(/\s+/g, ' ').trim();
        const chars = Array.from(text);
        if (chars.length > 600) text = chars.slice(0, 600).join('') + '…';
        return '- ' + result.call.id + ': ' + text;
    }).join('\n');
}

// Prompts saved by an older setup have no {results} placeholder, so the
// rendered text is followed by the results instead of silently losing them.
function followUpPrompt(prompts, question, results) {
    const template = String(prompts.toolResults);
    const resultsText = inlineResults(results);
    let rendered = renderPrompt(template, { question, results: resultsText });
    if (!template.includes('{question}')) rendered = 'Исходная задача пользователя:\n' + question + '\n\n' + rendered;
    if (!template.includes('{results}')) rendered += '\n\n' + resultsText;
    return rendered;
}

function isAttachUnavailable(error) {
    return /exposes no Add files button|Attach the file manually/i.test(String(error?.message || ''));
}

function createAgent({ config, browser, mcpFactory = (cfg, log) => new McpManager(cfg, log), coddyFactory = (cfg, log) => new CoddyCommands(cfg, { log }), log = () => {} }) {
    const sessions = new Map();
    const imageServer = new ImageServer(config.home);
    let coddyCommands;    let peer;
    let disposed = false;

    // Coddy starts a fresh ACP session when its agent process is gone, so the
    // ids it sends here are the only stable link between a chat and its Google
    // dialogue. Kept in one small line per session for diagnosing resumes.
    function logSessionParams(method, params) {
        try {
            const file = path.join(config.home || os.homedir(), 'gooddy', 'session-debug.log');
            fs.mkdirSync(path.dirname(file), { recursive: true });
            fs.appendFileSync(file, JSON.stringify({
                at: new Date().toISOString(),
                method,
                sessionId: String(params?.sessionId || ''),
                meta: params?._meta || null,
                cwd: String(params?.cwd || ''),
                envSessionId: process.env.CODDY_SESSION_ID || '',
                paramKeys: Object.keys(params || {}),
                mcpServers: (Array.isArray(params?.mcpServers) ? params.mcpServers : []).map((server) => ({
                    name: server?.name, type: server?.type, command: server?.command, url: server?.url,
                })),
            }) + '\n');
        } catch {}
    }

    // Diagnostic dump for ACP handshakes and the tool manifest that is about to
    // be attached to a Google prompt. Kept small and secret-free on purpose.
    function debugDump(name, value) {
        try {
            const file = path.join(config.home || os.homedir(), 'gooddy', 'acp-debug.jsonl');
            fs.mkdirSync(path.dirname(file), { recursive: true });
            fs.appendFileSync(file, JSON.stringify({ at: new Date().toISOString(), name, value }) + '\n');
        } catch {}
    }

    function clearIdleTimer(session) {
        if (session.idleTimer) clearTimeout(session.idleTimer);
        session.idleTimer = null;
    }

    function scheduleIdleClose(session) {
        clearIdleTimer(session);
        if (disposed || session.active || !session.tabId) return;
        session.idleTimer = setTimeout(async () => {
            session.idleTimer = null;
            if (session.active || disposed) return;
            await session.mcp?.close();
            session.mcp = null;
            session.mcpReady = false;
            try {
                await browser.close(session);
                session.tabId = 0;
            } catch (error) {
                log('Idle browser close failed: ' + error.message);
            }
        }, config.idleCloseMs);
        session.idleTimer.unref?.();
    }

    function update(sessionId, value) {
        peer?.notify('session/update', { sessionId, update: value });
    }

    function chunk(sessionId, text) {
        if (text) peer?.notify('session/update', {
            sessionId,
            update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text } },
        });
    }


    // Pictures Google generated are appended to the same assistant message as
    // a Markdown image link. Coddy drops image content blocks and refuses data:
    // images, so the bytes are served from a loopback HTTP server instead.
    async function sendAnswerImages(session) {
        const images = Array.isArray(session.answerImages) ? session.answerImages : [];
        session.answerImages = [];
        for (const image of images) {
            if (!image?.data || !image?.mimeType) continue;
            try {
                const url = await imageServer.publish(Buffer.from(image.data, 'base64'), image.mimeType);
                chunk(session.id, '\n\n' + imageMarkdown(url, image.alt) + '\n');
            } catch (error) {
                log('Answer image could not be published: ' + error.message);
            }
        }
    }

    function requireSession(sessionId) {
        const session = sessions.get(sessionId);
        if (!session) throw new RpcError(-32002, 'Unknown session', { sessionId });
        return session;
    }

    // Coddy omits its session id from session/new, so session-scoped tools ask
    // the local API once and share the answer with Coddy native discovery.
    async function ensureParentSession(session, signal) {
        if (session.parentSessionId) {
            if (coddyCommands) coddyCommands.parentSessionId = session.parentSessionId;
            return session.parentSessionId;
        }
        const id = await resolveParentSessionId(config, session, { signal });
        if (id && coddyCommands) coddyCommands.parentSessionId = id;
        return id;
    }

    async function callBrowser(session, text, onChunk, signal, attachments = []) {
        const attachmentTokens = attachments.reduce((total, item) => total + Math.ceil((item.data?.length || 0) / 2), 0);
        session.contextTokens += estimateTokens(text) + attachmentTokens;
        let answer;
        try {
            answer = await browser.prompt(session, text, onChunk, signal, attachments);
        } catch (error) {
            // A stale or wedged AI Mode composer sometimes keeps the query in
            // the input without starting a turn. One retry in a fresh tab is
            // safe: the error means the first query was never submitted.
            const submissionFailure = /did not accept the programmatic submission/i.test(String(error?.message || ''));
            if (!submissionFailure || typeof browser.rotate !== 'function') throw error;
            log('Google did not accept the submission; retrying in a fresh AI Mode tab');
            answer = await browser.rotate(session, text, onChunk, signal, attachments);
        }
        session.contextTokens += estimateTokens(answer);
        return answer;
    }

    async function compactSession(session, signal) {
        if (!session.tabId || !session.contextTokens) return false;
        const prompts = readPrompts(config.promptsConfigPath);
        const instruction = attachment('coddy-compaction-instruction.md', compactionPrompt(prompts), 'text/markdown');
        const rawSummary = await callBrowser(session, '/compact', undefined, signal, [instruction]);
        const filter = new ToolBlockFilter();
        const summary = (filter.push(rawSummary) + filter.finish()).trim();
        if (!summary) throw new Error('Google AI Mode returned an empty compaction summary');
        const handoff = attachment('coddy-compacted-context.md', handoffPrompt(summary, session.turns, config.compactKeepRecentTurns, prompts), 'text/markdown');
        const seed = prompts.compactionSeed;
        const acknowledgement = await browser.rotate(session, seed, undefined, signal, [handoff]);
        session.contextTokens = estimateTokens(seed) + Math.ceil(handoff.data.length / 2) + estimateTokens(acknowledgement);
        session.contextSignature = '';
        session.contextFiles = {};
        session.turns = [];
        session.summary = summary;
        session.compactions++;
        chunk(session.id, 'Контекст сжат; продолжение перенесено в новый диалог Google AI Mode.\n');
        return true;
    }

    async function ensureMcp(session) {
        if (!session.mcp) {
            session.mcp = mcpFactory(config, log);
            const servers = loadMcpConfigs(config, session.cwd, session.suppliedMcp);
            const failures = await session.mcp.connect(servers);
            for (const failure of failures) log('MCP unavailable: ' + failure);
            session.mcpReady = true;
        }
        return session.mcp;
    }

    async function buildSessionContext(session, tools, signal) {
        coddyCommands ||= coddyFactory(config, log);
        const prompts = readPrompts(config.promptsConfigPath);
        let runtime = {};
        if (typeof coddyCommands.sessionContext === 'function') {
            try {
                runtime = await coddyCommands.sessionContext(session, signal);
            } catch (error) {
                if (signal.aborted || error?.name === 'AbortError') throw error;
                log('Coddy session context discovery failed: ' + error.message);
            }
        }
        const context = buildContextAttachments({ config, session, tools, runtime, prompts });
        debugDump('context', {
            attachments: context.attachments.map((item) => item.name),
            systemPrompt: context.systemPrompt,
        });
        return context;
    }

    async function askPermission(session, call, toolCallId, signal) {
        const key = grantKey(call.id, call.arguments);
        if (session.grants.has(key)) return true;
        const toolCall = {
            toolCallId,
            title: call.id,
            kind: toolKind(call.id),
            status: 'pending',
            rawInput: call.arguments,
            content: [{ type: 'text', text: call.id + '\n' + JSON.stringify(call.arguments, null, 2) }],
        };
        const response = await peer.request('session/request_permission', {
            sessionId: session.id,
            toolCall,
            options: [
                { optionId: 'allow', name: 'Allow', kind: 'allow_once' },
                { optionId: 'reject', name: 'Reject', kind: 'reject_once' },
            ],
        }, 300000, signal);
        const selected = permissionOutcome(response);
        if (selected === 'allow_always') session.grants.add(key);
        return selected === 'allow' || selected === 'allow_always';
    }


    function toolContent(call) {
        return [{ type: 'content', content: { type: 'text', text: call.id + '\n' + JSON.stringify(call.arguments, null, 2) } }];
    }

    // Keeps the debug log readable when a tool call carries a whole file body.
    function previewArguments(args) {
        const preview = {};
        for (const [key, value] of Object.entries(args || {})) {
            preview[key] = typeof value === 'string' && value.length > 160 ? value.slice(0, 160) + '…' : value;
        }
        return preview;
    }


    async function executeCall(session, call, index, signal) {
        const toolCallId = 'gooddy_' + crypto.randomBytes(8).toString('hex');
        update(session.id, {
            sessionUpdate: 'tool_call', toolCallId, title: call.id,
            kind: toolKind(call.id), status: 'pending', rawInput: call.arguments, content: toolContent(call),
        });
        const entry = session.mcp?.tools.get(call.id) || session.nativeTools?.find((item) => item.id === call.id);
        const native = entry?.operation ? entry : null;
        const isMcp = Boolean(session.mcp?.tools.has(call.id));
        const permitted = isMcp
            ? session.modeMcp?.allowed && matchesMcpTool(call.id, session.modeMcp.patterns)
            : matchesTool(call.id, session.modeTools || []);
        if (!permitted) {
            const output = 'Error: tool is not available in ' + session.mode + ' mode: ' + call.id + '. Available tools are listed in gooddy-tools.json.';
            update(session.id, {
                sessionUpdate: 'tool_call_update', toolCallId, status: 'failed',
                content: [{ type: 'content', content: { type: 'text', text: output } }],
            });
            return { call, output, ok: false };
        }
        if (!entry) {
            const output = 'Error: tool is not available: ' + call.id;
            update(session.id, {
                sessionUpdate: 'tool_call_update', toolCallId, status: 'failed',
                content: [{ type: 'content', content: { type: 'text', text: output } }],
            });
            return { call, output, ok: false };
        }
        const invalid = validateToolArguments(entry.tool, call.arguments);
        if (invalid) {
            const output = 'Error: invalid arguments for ' + call.id + ': ' + invalid;
            update(session.id, {
                sessionUpdate: 'tool_call_update', toolCallId, status: 'failed',
                content: [{ type: 'content', content: { type: 'text', text: output } }],
            });
            return { call, output, ok: false };
        }
        let allowed = false;
        try {
            allowed = await askPermission(session, call, toolCallId, signal);
        } catch (error) {
            if (error?.name === 'AbortError') throw error;
            const output = 'Error: permission request failed: ' + error.message;
            update(session.id, {
                sessionUpdate: 'tool_call_update', toolCallId, status: 'failed',
                content: [{ type: 'content', content: { type: 'text', text: output } }],
            });
            return { call, output, ok: false };
        }
        if (!allowed) {
            const output = 'Tool call was rejected by the user.';
            update(session.id, {
                sessionUpdate: 'tool_call_update', toolCallId, status: 'failed',
                content: [{ type: 'content', content: { type: 'text', text: output } }],
            });
            return { call, output, ok: false };
        }
        update(session.id, { sessionUpdate: 'tool_call_update', toolCallId, status: 'in_progress', content: toolContent(call) });
        debugDump('tool_call', { id: call.id, arguments: previewArguments(call.arguments) });
        const started = Date.now();
        const heartbeatMs = Number(config.toolHeartbeatMs) > 0 ? Number(config.toolHeartbeatMs) : 10000;
        const heartbeat = setInterval(() => {
            const seconds = Math.round((Date.now() - started) / 1000);
            update(session.id, {
                sessionUpdate: 'tool_call_update', toolCallId, status: 'in_progress',
                content: toolContent(call).concat([{ type: 'content', content: { type: 'text', text: '⏳ выполняется ' + seconds + ' с' } }]),
            });
        }, heartbeatMs);
        heartbeat.unref?.();
        try {
            let result;
            if (entry.handler) {
                result = await entry.handler(call.arguments, signal);
            } else if (native) {
                coddyCommands ||= coddyFactory(config, log);
                result = await coddyCommands.execute(native.operation, session, call.arguments, signal);
            } else {
                result = await session.mcp.call(call.id, call.arguments, signal);
            }
            const payload = typeof result === 'string' ? { text: result, isError: false } : result;
            const output = String(payload?.text || '').slice(0, 60000);
            const ok = !payload?.isError;
            update(session.id, {
                sessionUpdate: 'tool_call_update', toolCallId, status: ok ? 'completed' : 'failed',
                content: [{ type: 'content', content: { type: 'text', text: output } }],
            });
            return { call, output, ok };
        } catch (error) {
            if (signal.aborted || error?.name === 'AbortError') throw error;
            const output = 'Error: ' + error.message;
            update(session.id, {
                sessionUpdate: 'tool_call_update', toolCallId, status: 'failed',
                content: [{ type: 'content', content: { type: 'text', text: output } }],
            });
            return { call, output, ok: false };
        } finally {
            clearInterval(heartbeat);
        }
    }

    async function runPrompt(session, prompt) {
        if (session.active) throw new RpcError(-32603, 'A prompt is already running in this session');
        const parsed = parsePrompt(prompt, session.cwd);
        const prompts = readPrompts(config.promptsConfigPath);
        let text = parsed.text.replace(/<turn_context>[\s\S]*?<\/turn_context>/gi, '').trim();
        const history = splitHistoryPrompt(text);
        if (history) {
            text = history.message;
            if (config.historyMode !== 'drop') {
                parsed.attachments.unshift(attachment('coddy-conversation.md', history.history, 'text/markdown'));
            }
        }
        if (!text.trim()) throw new RpcError(-32602, 'Prompt has no text');
        const promptLimit = Number(config.googlePromptMaxChars) || 8192;
        if (text.length > promptLimit) {
            throw new RpcError(-32602, 'Google AI Mode text exceeds the ' + promptLimit + '-character limit. Shorten the request or provide the details as attachments.');
        }
        // Coddy gives a new ACP session after its restart, but the chat bundle
        // still identifies the chat. Restore that chat's Google dialogue before
        // the browser opens a fresh one.
        if (!session.chatId) session.chatId = findChatId(config.home, session.cwd, text);
        if (session.chatId && !session.savedUrl) {
            const chatDialogue = loadChatDialogue(config.home, session.chatId);
            if (chatDialogue?.url) {
                session.savedUrl = chatDialogue.url;
                session.dialogueUrl = chatDialogue.url;
                if (!session.title && chatDialogue.title) session.title = chatDialogue.title;
            }
        }
        session.active = true;
        clearIdleTimer(session);
        session.controller = new AbortController();
        const signal = session.controller.signal;
        try {
            if (text.trim() === '/sessions') {
                const dialogues = typeof browser.listSessions === 'function' ? browser.listSessions() : [];
                const lines = dialogues.length
                    ? dialogues.map((entry) => [
                        entry.sessionId === session.id ? '>' : ' ',
                        entry.sessionId,
                        entry.title || '(untitled)',
                        entry.url,
                    ].join(' | '))
                    : ['No saved Google dialogue bindings.'];
                chunk(session.id, lines.join('\n') + '\n');
                return { stopReason: 'end_turn' };
            }
            if (text.trim() === '/compact') {
                if (!config.compactEnabled) throw new RpcError(-32601, 'Compaction is disabled');
                if (!await compactSession(session, signal)) chunk(session.id, 'Нечего сжимать: диалог Google AI Mode ещё не начат.\n');
                return { stopReason: 'end_turn' };
            }
            if (!session.title) session.title = text.trim().split(/\r?\n/)[0].slice(0, 100);
            if (shouldCompact(session, text, config)) await compactSession(session, signal);
            await ensureParentSession(session, signal).catch((error) => {
                if (signal.aborted || error?.name === 'AbortError') return;
                log('Coddy session id resolution failed: ' + error.message);
            });
            let mcp = null;
            const modeConfig = readModeConfig(config.modesConfigPath)[session.mode]
                || { tools: [], mcp: { allowed: false, patterns: [] } };
            const modeTools = modeConfig.tools;
            const modeMcp = modeConfig.mcp;
            session.modeTools = modeTools;
            session.modeMcp = modeMcp;
            const questionClient = {
                request(method, params, timeoutMs, requestSignal) {
                    if (!peer) return Promise.reject(new Error('cannot ask the user: no ACP client is connected'));
                    return peer.request(method, params, timeoutMs, requestSignal);
                },
                elicitation: Boolean(clientCapabilities?.elicitation?.form),
            };
            const available = [
                ...createBasicTools(session, config),
                ...createMemoryTools(session, config),
                ...createPlanTools(session, config, {
                    resolveSessionId: () => resolveParentSessionId(config, session),
                }),
                ...createQuestionTools(session, config, questionClient),
            ];
            // The full toolset adds MCP and Coddy capabilities. A mode opts in
            // through its `mcp` setting, so plan and ask do not pay discovery
            // cost for tools they cannot call.
            const wantsExtras = config.toolset === 'full' && (modeMcp.allowed
                || modeTools.some((pattern) => pattern === '*' || pattern.startsWith('coddy_')));
            if (wantsExtras) {
                mcp = await ensureMcp(session);
                coddyCommands ||= coddyFactory(config, log);
                if (session.parentSessionId) coddyCommands.parentSessionId = session.parentSessionId;
                try {
                    available.push(...await coddyCommands.discover(session, signal));
                } catch (error) {
                    if (signal.aborted || error?.name === 'AbortError') throw error;
                    log('Coddy native capability discovery failed: ' + error.message);
                }
            }
            const nativeTools = available.filter((entry) => matchesTool(entry.id, modeTools));
            session.nativeTools = nativeTools;
            const mcpTools = mcp && modeMcp.allowed
                ? [...mcp.tools.values()].filter((entry) => matchesMcpTool(entry.id, modeMcp.patterns))
                : [];
            const tools = [...mcpTools, ...nativeTools];
            debugDump('tools', { mode: session.mode, ids: tools.map((entry) => entry.id), mcp: modeMcp.allowed });
            let contextPack = await buildSessionContext(session, tools.length ? tools : null, signal);
            let appliedContextFiles = session.contextFiles || {};
            let pendingResults = null;
            for (let round = 0; round < config.maxToolRounds; round++) {
                const filter = new ToolBlockFilter();
                const answerFilter = new AnswerArtifactFilter();
                const roundAttachments = round === 0 ? [...parsed.attachments] : [];
                const contextUpdates = contextPack.attachments.filter((item) => contextPack.fingerprints[item.name] !== appliedContextFiles[item.name]);
                roundAttachments.push(...contextUpdates);
                if (round > 0) roundAttachments.push(buildToolResultsAttachment(pendingResults, round, prompts));
                const turnPrompt = round === 0
                    ? text
                    : followUpPrompt(prompts, text, pendingResults);
                debugDump('prompt', {
                    round,
                    attachments: roundAttachments.map((item) => item.name),
                    promptChars: turnPrompt.length,
                });
                let answer;
                try {
                    answer = await callBrowser(session, turnPrompt, (value) => chunk(session.id, answerFilter.push(filter.push(value))), signal, roundAttachments);
                } catch (error) {
                    const inline = round > 0 && isAttachUnavailable(error)
                        ? inlineToolResults(pendingResults, round, Math.floor((Number(config.googlePromptMaxChars) || 8192) * 0.75), prompts)
                        : '';
                    if (!inline) throw error;
                    // Upload happens before sending, so nothing was posted yet: retry as plain text.
                    log('Attachment upload unavailable; sending tool results inline');
                    answer = await callBrowser(session, inline, (value) => chunk(session.id, answerFilter.push(filter.push(value))), signal, []);
                    roundAttachments.length = 0;
                }

                if (contextUpdates.length && roundAttachments.length) {
                    appliedContextFiles = { ...appliedContextFiles, ...contextPack.fingerprints };
                    session.contextFiles = appliedContextFiles;
                    session.contextSignature = contextPack.signature;
                }
            chunk(session.id, answerFilter.push(filter.finish()) + answerFilter.finish());
                await sendAnswerImages(session);
                if (session.chatId && session.savedUrl) saveChatDialogue(config.home, session.chatId, session.savedUrl, session.title);
                let calls;
                try {
                    calls = parseToolCalls(answer);
                } catch (error) {
                    pendingResults = [{ call: { id: 'gooddy-tools', arguments: {} }, output: 'Error: invalid tool protocol: ' + error.message, ok: false }];
                    contextPack = await buildSessionContext(session, tools.length ? tools : null, signal);
                    continue;
                }
                if (!calls.length) {
                    if (answer.trim()) session.turns.push({ user: text, assistant: answer });
                    return { stopReason: 'end_turn' };
                }
                if (!tools.length || !calls.some((call) => {
                    const isMcp = Boolean(session.mcp?.tools.has(call.id));
                    return isMcp
                        ? session.modeMcp?.allowed && matchesMcpTool(call.id, session.modeMcp.patterns)
                        : matchesTool(call.id, modeTools);
                })) return { stopReason: 'agent_refused' };
                const results = [];
                for (let index = 0; index < calls.length; index++) {
                    results.push(await executeCall(session, calls[index], index, signal));
                }
                pendingResults = results;
                contextPack = await buildSessionContext(session, tools, signal);
            }
            return { stopReason: 'max_turns' };
        } catch (error) {
            if (signal.aborted || error?.name === 'AbortError') return { stopReason: 'cancelled' };
            throw error;
        } finally {
            session.active = false;
            session.controller = null;
            scheduleIdleClose(session);
        }
    }

    let clientCapabilities = {};
    const handler = {
        setPeer(value) {
            peer = value;
        },
        async request(method, params, message) {
            switch (method) {
                case 'initialize':
                    clientCapabilities = params?.clientCapabilities || {};
                    debugDump('initialize', {
                        clientCapabilities,
                        clientInfo: params?.clientInfo || {},
                        protocolVersion: params?.protocolVersion,
                    });
                    log('ACP clientCapabilities: ' + JSON.stringify(clientCapabilities) + ' clientInfo: ' + JSON.stringify(params?.clientInfo || {}));
                    return {
                        protocolVersion: 1,
                        agentCapabilities: {
                            loadSession: true,
                            sessionCapabilities: { close: {} },
                            promptCapabilities: { image: true, audio: false, embeddedContext: true },
                            mcpCapabilities: { http: true, sse: false },
                        },
                        agentInfo: { name: 'gooddy-acp', title: 'Google AI Mode through Chrome DevTools', version: '0.1.0' },
                        authMethods: [],
                    };
                case 'authenticate':
                    return {};
                case 'session/load': {
                    logSessionParams('session/load', params);
                    const id = String(params.sessionId || '').trim() || ('gooddy_' + crypto.randomBytes(12).toString('hex'));
                    let session = sessions.get(id);
                    if (!session) {
                        const saved = typeof browser.loadDialogue === 'function'
                            ? browser.loadDialogue(id)
                            : null;
                        session = {
                            id,
                            cwd: params.cwd || process.cwd(),
                            systemPrompt: String(params.systemPrompt || params.system_prompt || params.instructions || params._meta?.systemPrompt || '').trim(),
                            parentSessionId: process.env.CODDY_SESSION_ID || '',
                            contextSignature: '',
                            contextFiles: {},
                            mode: 'agent',
                            title: saved?.title || '',
                            suppliedMcp: Array.isArray(params.mcpServers) ? params.mcpServers : [],
                            grants: new Set(),
                            mcp: null,
                            mcpReady: false,
                            nativeTools: [],
                            modeTools: [],
                            modeMcp: { allowed: false, patterns: [] },
                            active: false,
                            idleTimer: null,
                            controller: null,
                            browserId: '',
                            tabId: 0,
                            savedUrl: saved?.url || '',
                            dialogueUrl: saved?.url || '',
                            chatId: '',
                            restoredDialogue: false,
                            contextTokens: 0,
                            turns: [],
                            summary: '',
                            compactions: 0,
                        };
                        sessions.set(id, session);
                    }
                    return {
                        sessionId: id,
                        models: { currentModelId: 'google-ai-mode', availableModels: [{ modelId: 'google-ai-mode', name: 'Google AI Mode' }] },
                        configOptions: configOptions(session),
                        modes: {
                            currentModeId: session.mode,
                            availableModes: [
                                { id: 'agent', name: 'Agent', description: 'AI Mode with approved MCP tools' },
                                { id: 'plan', name: 'Plan', description: 'AI Mode without tool execution' },
                                { id: 'ask', name: 'Ask', description: 'AI Mode without tool execution' },
                            ],
                        },
                    };
                }
                case 'session/new': {
                    logSessionParams('session/new', params);
                    const id = 'gooddy_' + crypto.randomBytes(12).toString('hex');
                    const session = {
                        id,
                        cwd: params.cwd || process.cwd(),
                        parentSessionId: process.env.CODDY_SESSION_ID || '',
                        systemPrompt: String(params.systemPrompt || params.system_prompt || params.instructions || params._meta?.systemPrompt || '').trim(),
                        contextSignature: '',
                        contextFiles: {},
                        mode: 'agent',
                        title: '',
                        suppliedMcp: Array.isArray(params.mcpServers) ? params.mcpServers : [],
                        grants: new Set(),
                        mcp: null,
                        mcpReady: false,
                        nativeTools: [],
                        modeTools: [],
                        modeMcp: { allowed: false, patterns: [] },
                        active: false,
                        idleTimer: null,
                        controller: null,
                        browserId: '',
                        tabId: 0,
                        savedUrl: '',
                        dialogueUrl: '',
                        chatId: '',
                        restoredDialogue: false,
                        contextTokens: 0,
                        turns: [],
                        summary: '',
                        compactions: 0,
                    };
                    sessions.set(id, session);
                    return {
                        sessionId: id,
                        models: { currentModelId: 'google-ai-mode', availableModels: [{ modelId: 'google-ai-mode', name: 'Google AI Mode' }] },
                        configOptions: configOptions(session),
                        modes: {
                            currentModeId: session.mode,
                            availableModes: [
                                { id: 'agent', name: 'Agent', description: 'AI Mode with approved MCP tools' },
                                { id: 'plan', name: 'Plan', description: 'AI Mode without tool execution' },
                                { id: 'ask', name: 'Ask', description: 'AI Mode without tool execution' },
                            ],
                        },
                    };
                }
                case 'session/prompt': {
                    const session = requireSession(params.sessionId);
                    return runPrompt(session, params.prompt);
                }
                case 'session/cancel': {
                    const session = sessions.get(params.sessionId);
                    session?.controller?.abort();
                    return null;
                }
                case 'session/close': {
                    const session = sessions.get(params.sessionId);
                    if (session) {
                        clearIdleTimer(session);
                        session.controller?.abort();
                        await session.mcp?.close();
                        await browser.close(session).catch((error) => log('Browser close failed: ' + error.message));
                        sessions.delete(params.sessionId);
                    }
                    return {};
                }
                case 'session/set_mode': {
                    const session = requireSession(params.sessionId);
                    if (!['agent', 'plan', 'ask'].includes(params.modeId)) throw new RpcError(-32602, 'Unknown mode: ' + params.modeId);
                    session.mode = params.modeId;
                    update(session.id, { sessionUpdate: 'current_mode_update', currentModeId: session.mode });
                    update(session.id, { sessionUpdate: 'config_option_update', configOptions: configOptions(session) });
                    return null;
                }
                case 'session/set_model': {
                    requireSession(params.sessionId);
                    if (params.modelId !== 'google-ai-mode') throw new RpcError(-32602, 'Unknown model: ' + params.modelId);
                    return {};
                }
                case 'session/set_config_option': {
                    const session = requireSession(params.sessionId);
                    if (params.configId === 'mode') {
                        if (!['agent', 'plan', 'ask'].includes(params.value)) throw new RpcError(-32602, 'Unknown mode: ' + params.value);
                        session.mode = params.value;
                    } else if (params.configId === 'model') {
                        if (params.value !== 'google-ai-mode') throw new RpcError(-32602, 'Unknown model: ' + params.value);
                    } else {
                        throw new RpcError(-32601, 'Unsupported config option: ' + params.configId);
                    }
                    const options = configOptions(session);
                    update(session.id, { sessionUpdate: 'config_option_update', configOptions: options });
                    return { configOptions: options };
                }
                default:
                    throw new RpcError(-32601, 'Method not found: ' + method);
            }
        },
        sent(method, params, result) {
            if (method === 'session/new' && sessions.has(result?.sessionId)) {
                update(result.sessionId, {
                    sessionUpdate: 'available_commands_update',
                    availableCommands: availableCommands(config),
                });
            }
        },
        async notification(message) {
            if (message.method === 'session/cancel') {
                const session = sessions.get(message.params?.sessionId);
                session?.controller?.abort();
            }
        },
        async dispose() {
            if (disposed) return;
            disposed = true;
            for (const session of sessions.values()) {
                clearIdleTimer(session);
                session.controller?.abort();
                await session.mcp?.close();
                await browser.close(session).catch(() => {});
            }
            sessions.clear();
            await imageServer.close().catch(() => {});
            await browser.dispose?.().catch(() => {});
        },
    };
    return handler;
}

module.exports = { createAgent };