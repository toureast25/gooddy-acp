const test = require('node:test');
const assert = require('node:assert/strict');
const { RpcPeer } = require('../src/rpc');

test('incoming responses settle pending requests instead of invoking the handler', async () => {
    let requests = 0;
    const peer = new RpcPeer({ request() { requests++; } }, () => {});
    const pending = peer.request('tools/list', {}, 1000);
    peer.handleLine(JSON.stringify({ jsonrpc: '2.0', id: 1, result: { tools: [] } }));
    assert.deepEqual(await pending, { tools: [] });
    assert.equal(requests, 0);
    assert.equal(peer.pending.size, 0);
});

test('an already aborted signal rejects without sending an RPC request', async () => {
    const writes = [];
    const peer = new RpcPeer({}, (message) => writes.push(message));
    const controller = new AbortController();
    controller.abort();
    await assert.rejects(peer.request('session/request_permission', {}, 1000, controller.signal), (error) => error.name === 'AbortError');
    assert.equal(writes.length, 0);
});

test('aborting a pending request produces AbortError and removes its listener', async () => {
    const writes = [];
    const peer = new RpcPeer({}, (message) => writes.push(message));
    const controller = new AbortController();
    const pending = peer.request('session/request_permission', {}, 1000, controller.signal);
    controller.abort();
    await assert.rejects(pending, (error) => error.name === 'AbortError');
    assert.equal(writes.length, 1);
    assert.equal(peer.pending.size, 0);
});

test('session/new response is written before the command notification', async () => {
    const writes = [];
    let afterResponse;
    const peer = new RpcPeer({
        async request(method) {
            return method === 'session/new' ? { sessionId: 'gooddy_test' } : {};
        },
        sent(method, params, result) {
            if (method === 'session/new') {
                afterResponse = writes[writes.length - 1];
                peer.notify('session/update', { sessionId: result.sessionId, update: { sessionUpdate: 'available_commands_update', availableCommands: [{ name: 'compact' }] } });
            }
        },
    }, (message) => writes.push(message));
    peer.handleLine(JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'session/new', params: {} }));
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(afterResponse.id, 1);
    assert.equal(afterResponse.result.sessionId, 'gooddy_test');
    assert.equal(writes[1].method, 'session/update');
});
