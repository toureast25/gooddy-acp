package acp

import (
	"bufio"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"gooddy-acp/internal/jsonx"
)

// fakeClient writes JSON lines into the peer and decodes what the peer writes.
type fakeClient struct {
	peer   *Peer
	input  *io.PipeWriter
	output *io.PipeReader
	mu     sync.Mutex
	lines  []map[string]any
}

func newFakeClient(t *testing.T, handler Handler) *fakeClient {
	t.Helper()
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	peer := NewPeer(inReader, outWriter, handler)
	client := &fakeClient{peer: peer, input: inWriter, output: outReader}
	go func() {
		defer outWriter.Close()
		_ = peer.Run(context.Background())
	}()
	go func() {
		reader := bufio.NewReaderSize(outReader, 64*1024)
		for {
			line, err := reader.ReadString('\n')
			if line == "" && err != nil {
				return
			}
			trimmed := strings.TrimRight(line, "\r\n")
			if trimmed == "" {
				if err != nil {
					return
				}
				continue
			}
			decoded, err := jsonx.Parse([]byte(trimmed))
			if err != nil {
				continue
			}
			object, err := jsonx.Object(decoded)
			if err != nil {
				continue
			}
			client.mu.Lock()
			client.lines = append(client.lines, object)
			client.mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		client.input.Close()
		client.output.Close()
		peer.Close()
	})
	return client
}

func (c *fakeClient) send(line string) {
	if _, err := io.WriteString(c.input, line+"\n"); err != nil {
		panic(err)
	}
}

func (c *fakeClient) waitFor(t *testing.T, predicate func([]map[string]any) bool) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		snapshot := append([]map[string]any(nil), c.lines...)
		c.mu.Unlock()
		if predicate(snapshot) {
			return snapshot
		}
		time.Sleep(5 * time.Millisecond)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	t.Fatalf("timed out waiting for a response, got %v", c.lines)
	return nil
}

func TestRequestResponse(t *testing.T) {
	client := newFakeClient(t, Handler{
		Request: func(ctx context.Context, method string, params any) (any, error) {
			if method != "sum" {
				return nil, Errorf(-32601, "Method not found: %s", method)
			}
			values, _ := jsonx.Object(params)
			return map[string]any{"value": jsonx.Int(values["a"]) + jsonx.Int(values["b"])}, nil
		},
	})
	client.send(`{"jsonrpc":"2.0","id":7,"method":"sum","params":{"a":2,"b":3}}`)
	lines := client.waitFor(t, func(lines []map[string]any) bool { return len(lines) > 0 })
	if jsonx.Int(lines[0]["id"]) != 7 {
		t.Fatalf("id = %v", lines[0]["id"])
	}
	result, _ := jsonx.Object(lines[0]["result"])
	if jsonx.Int(result["value"]) != 5 {
		t.Fatalf("result = %v", lines[0]["result"])
	}
}

func TestHandlerErrorUsesItsCode(t *testing.T) {
	client := newFakeClient(t, Handler{
		Request: func(ctx context.Context, method string, params any) (any, error) {
			return nil, &Error{Code: -32002, Message: "Unknown session", Data: map[string]any{"sessionId": "x"}}
		},
	})
	client.send(`{"jsonrpc":"2.0","id":1,"method":"session/prompt","params":{}}`)
	lines := client.waitFor(t, func(lines []map[string]any) bool { return len(lines) > 0 })
	body, _ := jsonx.Object(lines[0]["error"])
	if jsonx.Int(body["code"]) != -32002 || jsonx.String(body["message"]) != "Unknown session" {
		t.Fatalf("error = %v", lines[0]["error"])
	}
	data, _ := jsonx.Object(body["data"])
	if jsonx.String(data["sessionId"]) != "x" {
		t.Fatalf("data = %v", body["data"])
	}
}

func TestParseErrorAndInvalidRequest(t *testing.T) {
	client := newFakeClient(t, Handler{})
	client.send(`{not json`)
	client.send(`{"jsonrpc":"1.0","id":1,"method":"x"}`)
	lines := client.waitFor(t, func(lines []map[string]any) bool { return len(lines) >= 2 })
	codes := []int64{0, 0}
	for index, line := range lines[:2] {
		body, _ := jsonx.Object(line["error"])
		codes[index] = jsonx.Int(body["code"])
	}
	if codes[0] != -32700 || codes[1] != -32600 {
		t.Fatalf("codes = %v", codes)
	}
}

func TestNotificationReachesHandler(t *testing.T) {
	seen := make(chan string, 1)
	client := newFakeClient(t, Handler{
		Notification: func(ctx context.Context, method string, params any) {
			seen <- method
		},
	})
	client.send(`{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":"s"}}`)
	select {
	case method := <-seen:
		if method != "session/cancel" {
			t.Fatalf("method = %q", method)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("notification was not handled")
	}
}

func TestNotificationDoesNotWriteAResponse(t *testing.T) {
	client := newFakeClient(t, Handler{
		Notification: func(ctx context.Context, method string, params any) {},
	})
	client.send(`{"jsonrpc":"2.0","method":"session/cancel","params":{}}`)
	time.Sleep(100 * time.Millisecond)
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.lines) != 0 {
		t.Fatalf("notification produced %v", client.lines)
	}
}

func TestPendingRequestSettlesIncomingResponse(t *testing.T) {
	client := newFakeClient(t, Handler{})
	done := make(chan any, 1)
	go func() {
		result, err := client.peer.Request(context.Background(), "session/request_permission", map[string]any{}, time.Second)
		if err != nil {
			done <- err
			return
		}
		done <- result
	}()
	lines := client.waitFor(t, func(lines []map[string]any) bool { return len(lines) > 0 })
	id := lines[0]["id"]
	payload, _ := jsonx.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"outcome": "allow"}})
	client.send(string(payload))
	select {
	case answer := <-done:
		object, err := jsonx.Object(answer)
		if err != nil || jsonx.String(object["outcome"]) != "allow" {
			t.Fatalf("answer = %v (err %v)", answer, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("request did not settle")
	}
}

func TestRequestHonoursContextCancellation(t *testing.T) {
	client := newFakeClient(t, Handler{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := client.peer.Request(ctx, "session/request_permission", map[string]any{}, time.Minute)
		done <- err
	}()
	client.waitFor(t, func(lines []map[string]any) bool { return len(lines) > 0 })
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled request returned no error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not settle the request")
	}
}

func TestRequestTimesOut(t *testing.T) {
	client := newFakeClient(t, Handler{})
	start := time.Now()
	_, err := client.peer.Request(context.Background(), "slow", map[string]any{}, 50*time.Millisecond)
	if err == nil {
		t.Fatal("timed out request returned no error")
	}
	if time.Since(start) > time.Second {
		t.Fatalf("timeout took %s", time.Since(start))
	}
}

func TestSentRunsAfterResponse(t *testing.T) {
	written := make(chan []map[string]any, 1)
	var client *fakeClient
	client = newFakeClient(t, Handler{
		Request: func(ctx context.Context, method string, params any) (any, error) {
			return map[string]any{"sessionId": "gooddy_test"}, nil
		},
		Sent: func(method string, params any, result any) {
			client.mu.Lock()
			snapshot := append([]map[string]any(nil), client.lines...)
			client.mu.Unlock()
			written <- snapshot
			client.peer.Notify("session/update", map[string]any{"sessionId": "gooddy_test"})
		},
	})
	client.send(`{"jsonrpc":"2.0","id":3,"method":"session/new","params":{}}`)
	select {
	case snapshot := <-written:
		if len(snapshot) != 1 || jsonx.Int(snapshot[0]["id"]) != 3 {
			t.Fatalf("response was not written before Sent: %v", snapshot)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Sent was not called")
	}
	lines := client.waitFor(t, func(lines []map[string]any) bool { return len(lines) >= 2 })
	if jsonx.String(lines[1]["method"]) != "session/update" {
		t.Fatalf("notification = %v", lines[1])
	}
}
