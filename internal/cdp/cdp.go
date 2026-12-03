// Package cdp speaks the Chrome DevTools Protocol over a WebSocket: numbered
// JSON-RPC requests, responses matched by id, and a channel for events. Values
// are decoded with the small in-tree jsonx codec, so the package pulls in no
// reflection-based JSON machinery.
package cdp

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"gooddy-acp/internal/jsonx"
	"gooddy-acp/internal/ws"
)

// Error is a protocol-level failure returned by Chrome.
type Error struct {
	Code    int64
	Message string
	Data    any
}

func (e *Error) Error() string {
	return fmt.Sprintf("cdp error %d: %s", e.Code, e.Message)
}

// Event is a notification Chrome sends on its own.
type Event struct {
	Method    string
	Params    any
	SessionID string
}

type response struct {
	Result any
	Error  *Error
}

// Client is one DevTools connection. Calls are safe for concurrent use.
type Client struct {
	conn      *ws.Conn
	mu        sync.Mutex
	next      int64
	pending   map[int64]chan response
	events    chan Event
	subscribers map[string][]chan Event
	done      chan struct{}
	closeOnce sync.Once
	err       error
}

// Dial connects to a DevTools WebSocket endpoint.
func Dial(endpoint string, timeout time.Duration) (*Client, error) {
	conn, err := ws.Dial(endpoint, timeout)
	if err != nil {
		return nil, err
	}
	client := &Client{
		conn:        conn,
		pending:     make(map[int64]chan response),
		events:      make(chan Event, 256),
		subscribers: make(map[string][]chan Event),
		done:        make(chan struct{}),
	}
	go client.readLoop()
	return client, nil
}

func (c *Client) readLoop() {
	for {
		_, payload, err := c.conn.ReadMessage()
		if err != nil {
			c.fail(err)
			return
		}
		decoded, err := jsonx.Parse(payload)
		if err != nil {
			continue
		}
		incoming, err := jsonx.Object(decoded)
		if err != nil {
			continue
		}
		if id := jsonx.Int(incoming["id"]); id != 0 {
			c.mu.Lock()
			waiter := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if waiter != nil {
				waiter <- response{
					Result: incoming["result"],
					Error:  parseError(incoming["error"]),
				}
			}
			continue
		}
		method := jsonx.String(incoming["method"])
		if method == "" {
			continue
		}
		event := Event{
			Method:    method,
			Params:    incoming["params"],
			SessionID: jsonx.String(incoming["sessionId"]),
		}
		select {
		case c.events <- event:
		default:
			// A slow reader must never stall the protocol.
		}
		c.mu.Lock()
		subscribers := append([]chan Event{}, c.subscribers[event.SessionID]...)
		subscribers = append(subscribers, c.subscribers[""]...)
		c.mu.Unlock()
		for _, channel := range subscribers {
			select {
			case channel <- event:
			default:
			}
		}
	}
}

func parseError(value any) *Error {
	if value == nil {
		return nil
	}
	object, err := jsonx.Object(value)
	if err != nil {
		return &Error{Message: fmt.Sprint(value)}
	}
	return &Error{
		Code:    jsonx.Int(object["code"]),
		Message: jsonx.String(object["message"]),
		Data:    object["data"],
	}
}

func (c *Client) fail(err error) {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.err = err
		for id, waiter := range c.pending {
			delete(c.pending, id)
			close(waiter)
		}
		c.mu.Unlock()
		close(c.done)
	})
}

// Call sends a browser-level command.
func (c *Client) Call(method string, params any) (any, error) {
	return c.CallSession("", method, params)
}

// CallSession sends a command inside an attached target session.
func (c *Client) CallSession(sessionID, method string, params any) (any, error) {
	c.mu.Lock()
	c.next++
	id := c.next
	waiter := make(chan response, 1)
	c.pending[id] = waiter
	c.mu.Unlock()

	request := map[string]any{"id": id, "method": method}
	if sessionID != "" {
		request["sessionId"] = sessionID
	}
	if params != nil {
		request["params"] = params
	}
	payload, err := jsonx.Encode(request)
	if err != nil {
		return nil, err
	}
	if err := c.conn.WriteText(payload); err != nil {
		c.fail(err)
		return nil, err
	}

	select {
	case answer, ok := <-waiter:
		if !ok {
			return nil, c.failure()
		}
		if answer.Error != nil {
			return nil, answer.Error
		}
		return answer.Result, nil
	case <-c.done:
		return nil, c.failure()
	}
}

func (c *Client) failure() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	return errors.New("cdp connection closed")
}

// Events delivers notifications. The channel is buffered and drops events when
// nobody reads it.
func (c *Client) Events() <-chan Event { return c.events }

// EventsFor delivers notifications of one target session, so several tabs can
// watch the protocol at once instead of stealing each other's events. An empty
// session id receives every event. The channel is buffered and drops events
// when nobody reads it.
func (c *Client) EventsFor(sessionID string) <-chan Event {
	channel := make(chan Event, 64)
	c.mu.Lock()
	c.subscribers[sessionID] = append(c.subscribers[sessionID], channel)
	c.mu.Unlock()
	return channel
}

// Done is closed when the connection ends.
func (c *Client) Done() <-chan struct{} { return c.done }

// Close ends the connection.
func (c *Client) Close() error {
	c.fail(errors.New("cdp connection closed by caller"))
	return c.conn.Close()
}
