package cdp

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

func startServer(t *testing.T, onOpen func(conn net.Conn)) (string, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		key := ""
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			if name, value, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(name), "Sec-WebSocket-Key") {
				key = strings.TrimSpace(value)
			}
		}
		sum := sha1.Sum([]byte(key + testGUID))
		_, _ = conn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
			"Sec-WebSocket-Accept: " + base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n"))
		onOpen(conn)
	}()
	return "ws://" + listener.Addr().String() + "/devtools/browser/test", func() { listener.Close() }
}

func readFrame(reader *bufio.Reader) (opcode byte, payload []byte, err error) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(reader, head); err != nil {
		return 0, nil, err
	}
	opcode = head[0] & 0x0F
	masked := head[1]&0x80 != 0
	length := uint64(head[1] & 0x7F)
	switch length {
	case 126:
		extended := make([]byte, 2)
		if _, err := io.ReadFull(reader, extended); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(extended))
	case 127:
		extended := make([]byte, 8)
		if _, err := io.ReadFull(reader, extended); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(extended)
	}
	var mask []byte
	if masked {
		mask = make([]byte, 4)
		if _, err := io.ReadFull(reader, mask); err != nil {
			return 0, nil, err
		}
	}
	payload = make([]byte, length)
	if _, err := io.ReadFull(reader, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		for index := range payload {
			payload[index] ^= mask[index%4]
		}
	}
	return opcode, payload, nil
}

func writeFrame(conn net.Conn, opcode byte, payload []byte) error {
	header := []byte{0x80 | opcode}
	if len(payload) < 126 {
		header = append(header, byte(len(payload)))
	} else {
		header = append(header, 126, byte(len(payload)>>8), byte(len(payload)))
	}
	_, err := conn.Write(append(header, payload...))
	return err
}

func TestCallMatchesTheResponseByIDAndEventsArrive(t *testing.T) {
	endpoint, stop := startServer(t, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		_ = writeFrame(conn, 0x1, []byte(`{"method":"Target.targetCreated","params":{"targetId":"t1"}}`))
		for {
			opcode, payload, err := readFrame(reader)
			if err != nil || opcode == 0x8 {
				return
			}
			var request struct {
				ID        int64  `json:"id"`
				Method    string `json:"method"`
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(payload, &request)
			response := `{"id":` + strconv.FormatInt(request.ID, 10) + `,"result":{"result":{"type":"number","value":42}}}`
			if err := writeFrame(conn, 0x1, []byte(response)); err != nil {
				return
			}
		}
	})
	defer stop()

	client, err := Dial(endpoint, 3*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer client.Close()

	var evaluation struct {
		Result struct {
			Type  string  `json:"type"`
			Value float64 `json:"value"`
		} `json:"result"`
	}
	if err := client.CallInto("Runtime.evaluate", map[string]any{"expression": "6*7"}, &evaluation); err != nil {
		t.Fatalf("call: %v", err)
	}
	if evaluation.Result.Value != 42 {
		t.Fatalf("value = %v, want 42", evaluation.Result.Value)
	}

	select {
	case event := <-client.Events():
		if event.Method != "Target.targetCreated" {
			t.Fatalf("event = %q", event.Method)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event arrived")
	}
}

func TestProtocolErrorBecomesAnError(t *testing.T) {
	endpoint, stop := startServer(t, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		_, payload, err := readFrame(reader)
		if err != nil {
			return
		}
		var request struct {
			ID int64 `json:"id"`
		}
		_ = json.Unmarshal(payload, &request)
		_ = writeFrame(conn, 0x1, []byte(`{"id":`+strconv.FormatInt(request.ID, 10)+`,"error":{"code":-32000,"message":"no such target"}}`))
	})
	defer stop()

	client, err := Dial(endpoint, 3*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer client.Close()
	_, err = client.Call("Target.attachToTarget", map[string]any{"targetId": "missing"})
	if err == nil || !strings.Contains(err.Error(), "no such target") {
		t.Fatalf("err = %v", err)
	}
}

func TestClosedConnectionFailsPendingCalls(t *testing.T) {
	endpoint, stop := startServer(t, func(conn net.Conn) {
		// Close immediately: the pending call must not hang.
	})
	defer stop()

	client, err := Dial(endpoint, 3*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer client.Close()
	if _, err := client.Call("Browser.getVersion", nil); err == nil {
		t.Fatal("a call on a closed connection must fail")
	}
}
