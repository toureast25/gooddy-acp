// Package cdp speaks the Chrome DevTools Protocol over a WebSocket: numbered
// JSON-RPC requests, responses matched by id, and a channel for events.
package cdp

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"gooddy-acp/internal/ws"
)

// Error is a protocol-level failure returned by Chrome.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("cdp error %d: %s", e.Code, e.Message)
}

// Event is a notification Chrome sends on its own.
type Event struct {
	Method    string
	Params    json.RawMessage
	SessionID string
}

type message struct {
	ID        int64           `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *Error          `json:"error,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
}

// Client is one DevTools connection. Calls are safe for concurrent use.
type Client struct {
	conn      *ws.Conn
	mu        sync.Mutex
	next      int64
	pending   map[int64]chan message
	events    chan Event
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
		conn:    conn,
		pending: make(map[int64]chan message),
		events:  make(chan Event, 256),
		done:    make(chan struct{}),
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
		var incoming message
		if err := json.Unmarshal(payload, &incoming); err != nil {
			continue
		}
		if incoming.ID != 0 {
			c.mu.Lock()
			waiter := c.pending[incoming.ID]
			delete(c.pending, incoming.ID)
			c.mu.Unlock()
			if waiter != nil {
				waiter <- incoming
			}
			continue
		}
		if incoming.Method == "" {
			continue
		}
		select {
		case c.events <- Event{Method: incoming.Method, Params: incoming.Params, SessionID: incoming.SessionID}:
		default:
			// A slow reader must never stall the protocol.
		}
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
func (c *Client) Call(method string, params any) (json.RawMessage, error) {
	return c.CallSession("", method, params)
}

// CallInto sends a command and decodes its result into out.
func (c *Client) CallInto(method string, params any, out any) error {
	result, err := c.Call(method, params)
	if err != nil {
		return err
	}
	if out == nil || len(result) == 0 {
		return nil
	}
	return json.Unmarshal(result, out)
}

// CallSession sends a command inside an attached target session.
func (c *Client) CallSession(sessionID, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	c.next++
	id := c.next
	waiter := make(chan message, 1)
	c.pending[id] = waiter
	c.mu.Unlock()

	request := message{ID: id, Method: method, SessionID: sessionID}
	if params != nil {
		encoded, err := json.Marshal(params)
		if err != nil {
			return nil, err
		}
		request.Params = encoded
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	if err := c.conn.WriteText(payload); err != nil {
		c.fail(err)
		return nil, err
	}

	select {
	case response, ok := <-waiter:
		if !ok {
			return nil, c.failure()
		}
		if response.Error != nil {
			return nil, response.Error
		}
		return response.Result, nil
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

// Done is closed when the connection ends.
func (c *Client) Done() <-chan struct{} { return c.done }

// Close ends the connection.
func (c *Client) Close() error {
	c.fail(errors.New("cdp connection closed by caller"))
	return c.conn.Close()
}
