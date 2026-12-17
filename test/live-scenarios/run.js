// Real-scenario checks for the Go provider, run the way Coddy runs it: the
// configured binary over ACP on stdin/stdout with only CODDY_HOME in the
// environment. Every scenario is a real prompt; the full transcript (chunks,
// tool calls, stop reason) is written to results/<name>.json so a failure can
// be read instead of guessed.
//
//   node test/live-scenarios/run.js            # all scenarios
//   node test/live-scenarios/run.js tool-read  # one scenario by name
const { spawn } = require('child_process');
const fs = require('fs');
const path = require('path');

const ROOT = path.join(__dirname, '..', '..');
const EXE = process.env.GOODDY_BIN || path.join(ROOT, 'dist', 'gooddy.exe');
const HOME = process.env.CODDY_HOME || path.join(process.env.USERPROFILE || '', '.coddy');
const RESULTS = path.join(__dirname, 'results');
const TIMEOUT_MS = Number(process.env.GOODDY_SCENARIO_TIMEOUT_MS || 180000);

function loadScenarios() {
    return JSON.parse(fs.readFileSync(path.join(__dirname, 'scenarios.json'), 'utf8'));
}

function runScenario(scenario) {
    return new Promise((resolve) => {
        const started = Date.now();
        const child = spawn(EXE, ['acp'], {
            cwd: ROOT,
            env: { ...process.env, CODDY_HOME: HOME },
            stdio: ['pipe', 'pipe', 'pipe'],
            windowsHide: true,
        });
        const record = {
            name: scenario.name,
            prompt: scenario.prompt,
            startedAt: new Date().toISOString(),
            chunks: [],
            toolCalls: [],
            notes: [],
            stopReason: '',
            error: '',
            stderr: '',
            elapsedMs: 0,
        };
        let buffer = '';
        const pending = new Map();

        let finished = false;
        const finish = (extra = {}) => {
            if (finished) return;
            finished = true;
            Object.assign(record, extra);
            record.elapsedMs = Date.now() - started;
            // The prompt response arrives before the last streamed chunks have
            // been read from stdout. Killing the child right away truncates the
            // answer, so let stdin close and the process drain first.
            const done = () => {
                record.answer = record.chunks.join('').trim();
                resolve(record);
            };
            const timer = setTimeout(() => {
                try {
                    child.kill();
                } catch {}
                done();
            }, 1000);
            child.once('close', () => {
                clearTimeout(timer);
                done();
            });
            try {
                child.stdin.end();
            } catch {
                try {
                    child.kill();
                } catch {}
                clearTimeout(timer);
                done();
            }
        };

        child.stderr.on('data', (chunk) => {
            record.stderr += chunk.toString();
        });

        child.stdout.on('data', (chunk) => {
            buffer += chunk.toString();
            let index;
            while ((index = buffer.indexOf('\n')) >= 0) {
                const line = buffer.slice(0, index).trim();
                buffer = buffer.slice(index + 1);
                if (!line) continue;
                let message;
                try {
                    message = JSON.parse(line);
                } catch {
                    continue;
                }
                // A server-to-client request can reuse the numeric id of the
                // client's pending session/prompt. Handle methods first: a
                // JSON-RPC response never has a method, so this cannot swallow
                // a real response.
                if (message.id != null && message.method) {
                    if (message.method === 'session/request_permission') {
                        record.notes.push('permission: allow');
                        child.stdin.write(JSON.stringify({
                            jsonrpc: '2.0',
                            id: message.id,
                            result: { outcome: { outcome: 'selected', optionId: 'allow' } },
                        }) + '\n');
                    } else if (message.method === 'session/request_question') {
                        record.notes.push('question: declined');
                        child.stdin.write(JSON.stringify({
                            jsonrpc: '2.0',
                            id: message.id,
                            result: { outcome: { outcome: 'declined' } },
                        }) + '\n');
                    } else {
                        record.notes.push('unsupported: ' + message.method);
                        child.stdin.write(JSON.stringify({
                            jsonrpc: '2.0',
                            id: message.id,
                            error: { code: -32601, message: 'unsupported: ' + message.method },
                        }) + '\n');
                    }
                    continue;
                }
                if (message.id != null && pending.has(message.id)) {
                    pending.get(message.id)(message);
                    pending.delete(message.id);
                    continue;
                }
                const update = message.params && message.params.update;
                if (!update) continue;
                if (update.sessionUpdate === 'agent_message_chunk') {
                    record.chunks.push((update.content && update.content.text) || '');
                } else if (update.sessionUpdate === 'tool_call') {
                    record.toolCalls.push({ id: update.toolCallId, title: update.title, status: update.status });
                } else if (update.sessionUpdate === 'tool_call_update') {
                    record.toolCalls.push({ id: update.toolCallId, status: update.status });
                }
            }
        });

        const request = (id, method, params, timeout) => new Promise((resolveRequest, reject) => {
            const timer = setTimeout(() => reject(new Error('timeout: ' + method)), timeout);
            pending.set(id, (message) => {
                clearTimeout(timer);
                resolveRequest(message);
            });
            child.stdin.write(JSON.stringify({ jsonrpc: '2.0', id, method, params }) + '\n');
        });

        (async () => {
            try {
                await request(1, 'initialize', { protocolVersion: 1, clientCapabilities: {} }, 20000);
                const created = await request(2, 'session/new', { cwd: ROOT, mcpServers: [] }, 20000);
                const sessionId = created.result && created.result.sessionId;
                if (!sessionId) throw new Error('no sessionId');
                const prompted = await request(3, 'session/prompt', {
                    sessionId,
                    prompt: [{ type: 'text', text: scenario.prompt }],
                }, TIMEOUT_MS);
                if (prompted.error) throw new Error(prompted.error.message || 'rpc error');
                record.stopReason = (prompted.result && prompted.result.stopReason) || '';
                finish();
            } catch (error) {
                finish({ error: error.message });
            }
        })();

        child.on('error', (error) => finish({ error: error.message }));
    });
}

async function main() {
    const only = process.argv.slice(2);
    const scenarios = loadScenarios().filter((scenario) => !only.length || only.includes(scenario.name));
    fs.mkdirSync(RESULTS, { recursive: true });
    const summary = [];
    for (const scenario of scenarios) {
        process.stdout.write('running ' + scenario.name + ' … ');
        const record = await runScenario(scenario);
        const checks = [];
        for (const expected of scenario.expect || []) {
            checks.push({ expected, ok: record.answer.includes(expected) });
        }
        if (scenario.expectCalls) {
            for (const call of scenario.expectCalls) {
                checks.push({ call, ok: record.toolCalls.some((item) => item.title === call || item.id === call) });
            }
        }
        record.checks = checks;
        record.passed = !record.error && checks.every((check) => check.ok);
        fs.writeFileSync(path.join(RESULTS, scenario.name + '.json'), JSON.stringify(record, null, 2) + '\n');
        summary.push({ name: scenario.name, passed: record.passed, stopReason: record.stopReason, error: record.error, answer: record.answer.slice(0, 400), checks });
        console.log(record.passed ? 'ok' : 'FAIL', '(' + Math.round(record.elapsedMs / 100) / 10 + 's)');
    }
    fs.writeFileSync(path.join(RESULTS, 'summary.json'), JSON.stringify(summary, null, 2) + '\n');
    const failed = summary.filter((item) => !item.passed);
    console.log('\n' + (summary.length - failed.length) + '/' + summary.length + ' scenarios passed');
    if (failed.length) {
        console.log('failed: ' + failed.map((item) => item.name).join(', '));
        process.exitCode = 1;
    }
}

main();
