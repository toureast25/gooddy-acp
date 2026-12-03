// Package acp is the JSON-RPC 2.0 transport the Coddy client speaks to the
// provider over stdin/stdout. It owns line framing, request/response matching,
// timeouts and cancellation; the provider itself lives in internal/agent.
package acp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"gooddy-acp/internal/jsonx"
)

// Error is a JSON-RPC error returned by a handler or by a remote peer.
type Error struct {
	Code    int
	Message string
	Data    any
}

func (e *Error) Error() string { return e.Message }

// Errorf builds an Error with the given JSON-RPC code.
func Errorf(code int, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Handler is the provider side of the protocol. Request returns the result of a
// client request; Notification handles a client notification. Sent runs after a
// successful response has been written, which is where session/new announces
// its available commands.
type Handler struct {
	Request      func(ctx context.Context, method string, params any) (any, error)
	Notification func(ctx context.Context, method string, params any)
	Sent         func(method string, params any, result any)
}

type pending struct {
	waiter chan any // result or *Error
}

// Peer is one JSON-RPC endpoint. All methods are safe for concurrent use.
type Peer struct {
	in      io.Reader
	out     io.Writer
	handler Handler

	writeMu sync.Mutex
	mu      sync.Mutex
	next    int64
	pending map[int64]pending
	closed  bool
}

// NewPeer builds a peer that reads requests from in and writes responses to out.
func NewPeer(in io.Reader, out io.Writer, handler Handler) *Peer {
	return &Peer{
		in:      in,
		out:     out,
		handler: handler,
		pending: make(map[int64]pending),
	}
}

// Run reads lines until the input ends. Requests are handled concurrently so a
// long session/prompt never blocks session/cancel or initialize.
func (p *Peer) Run(ctx context.Context) error {
	reader := bufio.NewReaderSize(p.in, 64*1024)
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			p.handleLine(ctx, trimLine(line))
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

func trimLine(line string) string {
	for len(line) > 0 && (line[len(line)-1] == '\n' || line[len(line)-1] == '\r') {
		line = line[:len(line)-1]
	}
	return line
}

func (p *Peer) handleLine(ctx context.Context, line string) {
	if line == "" {
		return
	}
	decoded, err := jsonx.Parse([]byte(line))
	if err != nil {
		p.write(map[string]any{
			"jsonrpc": "2.0",
			"id":      nil,
			"error":   map[string]any{"code": -32700, "message": "Parse error"},
		})
		return
	}
	message, err := jsonx.Object(decoded)
	if err != nil || jsonx.String(message["jsonrpc"]) != "2.0" {
		p.write(map[string]any{
			"jsonrpc": "2.0",
			"id":      nil,
			"error":   map[string]any{"code": -32600, "message": "Invalid Request"},
		})
		return
	}

	idValue, hasID := message["id"]
	method := jsonx.String(message["method"])
	params := message["params"]
	if params == nil {
		params = map[string]any{}
	}

	switch {
	case hasID && method == "":
		// A response to one of our own requests.
		p.settle(idValue, message)
	case hasID:
		go p.handleRequest(ctx, idValue, method, params)
	case method != "":
		if p.handler.Notification != nil {
			go p.handler.Notification(ctx, method, params)
		}
	default:
		p.write(map[string]any{
			"jsonrpc": "2.0",
			"id":      idValue,
			"error":   map[string]any{"code": -32600, "message": "Invalid Request"},
		})
	}
}

func (p *Peer) handleRequest(ctx context.Context, id any, method string, params any) {
	if p.handler.Request == nil {
		p.writeError(id, Errorf(-32601, "Method not found: %s", method))
		return
	}
	result, err := p.handler.Request(ctx, method, params)
	if err != nil {
		code := -32603
		message := err.Error()
		var data any
		var rpcError *Error
		if errors.As(err, &rpcError) {
			code = rpcError.Code
			message = rpcError.Message
			data = rpcError.Data
		}
		p.writeErrorData(id, code, message, data)
		return
	}
	if result == nil {
		// Node's peer writes `result: result ?? null`, so null results stay null
		// and session/set_mode keeps its documented null response.
		p.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": nil})
	} else {
		p.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	}
	if p.handler.Sent != nil {
		p.handler.Sent(method, params, result)
	}
}

func (p *Peer) writeError(id any, err *Error) {
	p.writeErrorData(id, err.Code, err.Message, err.Data)
}

func (p *Peer) writeErrorData(id any, code int, message string, data any) {
	body := map[string]any{"code": code, "message": message}
	if data != nil {
		body["data"] = data
	}
	p.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": body})
}

func (p *Peer) write(message map[string]any) {
	payload, err := jsonx.Encode(message)
	if err != nil {
		return
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.closed {
		return
	}
	_, _ = p.out.Write(append(payload, '\n'))
}

func (p *Peer) settle(id any, message map[string]any) {
	number, ok := intID(id)
	if !ok {
		return
	}
	p.mu.Lock()
	entry, exists := p.pending[number]
	if exists {
		delete(p.pending, number)
	}
	p.mu.Unlock()
	if !exists {
		return
	}
	remote := message["error"]
	if remote != nil {
		object, err := jsonx.Object(remote)
		if err != nil {
			entry.waiter <- &Error{Code: -32603, Message: fmt.Sprint(remote)}
			return
		}
		entry.waiter <- &Error{
			Code:    int(jsonx.Int(object["code"])),
			Message: jsonx.String(object["message"]),
			Data:    object["data"],
		}
		return
	}
	entry.waiter <- message["result"]
}

func intID(value any) (int64, bool) {
	switch typed := value.(type) {
	case int64:
		return typed, true
	case float64:
		return int64(typed), typed == float64(int64(typed))
	default:
		return 0, false
	}
}

// Request sends a request to the client and waits for its response.
func (p *Peer) Request(ctx context.Context, method string, params any, timeout time.Duration) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.writeMu.Lock()
	closed := p.closed
	p.writeMu.Unlock()
	if closed {
		return nil, errors.New("RPC peer is closed")
	}
	p.mu.Lock()
	p.next++
	id := p.next
	waiter := make(chan any, 1)
	p.pending[id] = pending{waiter: waiter}
	p.mu.Unlock()

	request := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		request["params"] = params
	}
	p.write(request)

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case answer := <-waiter:
		if rpcError, ok := answer.(*Error); ok {
			return nil, rpcError
		}
		return answer, nil
	case <-ctx.Done():
		p.forget(id)
		return nil, ctx.Err()
	case <-timer.C:
		p.forget(id)
		return nil, Errorf(-32603, "%s timed out", method)
	}
}

func (p *Peer) forget(id int64) {
	p.mu.Lock()
	delete(p.pending, id)
	p.mu.Unlock()
}

// Notify sends a notification to the client.
func (p *Peer) Notify(method string, params any) {
	p.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// Close fails every pending request and stops writing.
func (p *Peer) Close() {
	p.writeMu.Lock()
	p.closed = true
	p.writeMu.Unlock()
	p.mu.Lock()
	waiting := p.pending
	p.pending = make(map[int64]pending)
	p.mu.Unlock()
	for _, entry := range waiting {
		entry.waiter <- &Error{Code: -32603, Message: "RPC peer closed"}
	}
}
