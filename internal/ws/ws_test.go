package ws

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// The server side is written by hand here: the test must not depend on the code
// it verifies, and a real browser is too heavy for a unit test.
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
		sum := sha1.Sum([]byte(key + handshakeGUID))
		accept := base64.StdEncoding.EncodeToString(sum[:])
		_, _ = conn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\n" +
			"Upgrade: websocket\r\nConnection: Upgrade\r\n" +
			"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"))
		onOpen(conn)
	}()
	return "ws://" + listener.Addr().String() + "/devtools/browser/test", func() { listener.Close() }
}

func readClientFrame(reader *bufio.Reader) (opcode byte, payload []byte, err error) {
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

func writeServerFrame(conn net.Conn, opcode byte, payload []byte) error {
	header := []byte{0x80 | opcode}
	if len(payload) < 126 {
		header = append(header, byte(len(payload)))
	} else {
		header = append(header, 126, byte(len(payload)>>8), byte(len(payload)))
	}
	if _, err := conn.Write(append(header, payload...)); err != nil {
		return err
	}
	return nil
}

func TestAcceptKeyMatchesTheRFCExample(t *testing.T) {
	// RFC 6455 section 1.3.
	if got := AcceptKey("dGhlIHNhbXBsZSBub25jZQ=="); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("AcceptKey = %q", got)
	}
}

func TestDialEchoesATextFrame(t *testing.T) {
	endpoint, stop := startServer(t, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		for {
			opcode, payload, err := readClientFrame(reader)
			if err != nil {
				return
			}
			if opcode == OpClose {
				return
			}
			if err := writeServerFrame(conn, OpText, payload); err != nil {
				return
			}
		}
	})
	defer stop()

	conn, err := Dial(endpoint, 3*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if err := conn.WriteText([]byte(`{"id":1}`)); err != nil {
		t.Fatalf("write: %v", err)
	}
	opcode, payload, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if opcode != OpText || string(payload) != `{"id":1}` {
		t.Fatalf("opcode=%d payload=%q", opcode, payload)
	}
}

func TestPingIsAnsweredBeforeTheNextMessage(t *testing.T) {
	endpoint, stop := startServer(t, func(conn net.Conn) {
		_ = writeServerFrame(conn, OpPing, []byte("keepalive"))
		_ = writeServerFrame(conn, OpText, []byte("after-ping"))
		reader := bufio.NewReader(conn)
		opcode, payload, err := readClientFrame(reader)
		if err != nil {
			return
		}
		if opcode != OpPong || string(payload) != "keepalive" {
			return
		}
	})
	defer stop()

	conn, err := Dial(endpoint, 3*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_, payload, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(payload) != "after-ping" {
		t.Fatalf("payload = %q, want after-ping", payload)
	}
}

func TestCloseFrameBecomesEOF(t *testing.T) {
	endpoint, stop := startServer(t, func(conn net.Conn) {
		_ = writeServerFrame(conn, OpClose, nil)
	})
	defer stop()

	conn, err := Dial(endpoint, 3*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if _, _, err := conn.ReadMessage(); err != io.EOF {
		t.Fatalf("err = %v, want EOF", err)
	}
}
