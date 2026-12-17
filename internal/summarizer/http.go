// The endpoint speaks plain HTTP/1.1 over loopback. The provider has no HTTP
// stack of its own: like the DevTools client it talks to the socket directly, so
// the binary keeps its size and the protocol stays visible in one file.
package summarizer

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// Server is the loopback endpoint Coddy calls for a summary.
type Server struct {
	summarizer *Summarizer
	listener   net.Listener
	closed     bool
}

// NewServer wraps a summarizer in the endpoint.
func NewServer(summarizer *Summarizer) *Server {
	return &Server{summarizer: summarizer}
}

// Start binds 127.0.0.1:port and serves in the background.
func (s *Server) Start() error {
	address := fmt.Sprintf("127.0.0.1:%d", s.summarizer.config.Port)
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", address, err)
	}
	s.listener = listener
	go s.accept(listener)
	return nil
}

// Port is the bound port.
func (s *Server) Port() int {
	if s.listener == nil {
		return s.summarizer.config.Port
	}
	if address, ok := s.listener.Addr().(*net.TCPAddr); ok {
		return address.Port
	}
	return s.summarizer.config.Port
}

// Close stops the endpoint.
func (s *Server) Close() error {
	if s.closed || s.listener == nil {
		s.closed = true
		return nil
	}
	s.closed = true
	return s.listener.Close()
}

func (s *Server) accept(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go s.serve(conn)
	}
}

// serve handles one connection. Every response closes it: the endpoint answers
// a handful of requests per compaction, so keep-alive would only add state.
func (s *Server) serve(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(s.summarizer.config.Timeout + 30*time.Second))
	reader := bufio.NewReader(conn)
	request, err := readRequest(reader)
	if err != nil {
		writeError(conn, 400, "bad request: "+err.Error())
		return
	}
	s.summarizer.logf("request %s %s body=%d", request.Method, request.Path, len(request.Body))
	s.route(conn, request)
}

// httpRequest is the part of a request the endpoint needs.
type httpRequest struct {
	Method string
	Path   string
	Header map[string]string
	Body   []byte
}

func (r httpRequest) header(name string) string {
	return r.Header[strings.ToLower(name)]
}

func readRequest(reader *bufio.Reader) (httpRequest, error) {
	line, err := reader.ReadString('\n')
	if err != nil {
		return httpRequest{}, err
	}
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) < 2 {
		return httpRequest{}, fmt.Errorf("malformed request line %q", strings.TrimSpace(line))
	}
	request := httpRequest{Method: fields[0], Path: fields[1], Header: make(map[string]string)}
	if index := strings.IndexByte(request.Path, '?'); index >= 0 {
		request.Path = request.Path[:index]
	}
	for {
		headerLine, err := reader.ReadString('\n')
		if err != nil {
			return httpRequest{}, err
		}
		headerLine = strings.TrimRight(headerLine, "\r\n")
		if headerLine == "" {
			break
		}
		name, value, ok := strings.Cut(headerLine, ":")
		if !ok {
			continue
		}
		request.Header[strings.ToLower(strings.TrimSpace(name))] = strings.TrimSpace(value)
	}
	if strings.Contains(strings.ToLower(request.header("transfer-encoding")), "chunked") {
		body, err := readChunked(reader)
		if err != nil {
			return httpRequest{}, err
		}
		request.Body = body
		return request, nil
	}
	length, err := strconv.Atoi(request.header("content-length"))
	if err != nil || length <= 0 {
		return request, nil
	}
	if length > 64*1024*1024 {
		return httpRequest{}, fmt.Errorf("request body of %d bytes is too large", length)
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(reader, body); err != nil {
		return httpRequest{}, err
	}
	request.Body = body
	return request, nil
}

func readChunked(reader *bufio.Reader) ([]byte, error) {
	var body []byte
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		size, err := strconv.ParseInt(strings.SplitN(line, ";", 2)[0], 16, 64)
		if err != nil {
			return nil, fmt.Errorf("bad chunk size %q", line)
		}
		if size == 0 {
			return body, nil
		}
		chunk := make([]byte, size)
		if _, err := io.ReadFull(reader, chunk); err != nil {
			return nil, err
		}
		body = append(body, chunk...)
		if _, err := reader.ReadString('\n'); err != nil {
			return nil, err
		}
	}
}

func writeHead(conn net.Conn, status int, contentType string, length int) error {
	reason := "OK"
	switch status {
	case 200:
		reason = "OK"
	case 400:
		reason = "Bad Request"
	case 401:
		reason = "Unauthorized"
	case 404:
		reason = "Not Found"
	case 405:
		reason = "Method Not Allowed"
	case 500:
		reason = "Internal Server Error"
	case 502:
		reason = "Bad Gateway"
	}
	head := fmt.Sprintf("HTTP/1.1 %d %s\r\nContent-Type: %s\r\nConnection: close\r\n", status, reason, contentType)
	if length >= 0 {
		head += fmt.Sprintf("Content-Length: %d\r\n", length)
	}
	_, err := io.WriteString(conn, head+"\r\n")
	return err
}

// writeBody sends a complete response.
func writeBody(conn net.Conn, status int, contentType string, body []byte) {
	if err := writeHead(conn, status, contentType, len(body)); err != nil {
		return
	}
	_, _ = conn.Write(body)
}

// writeStream sends the head of a response that is streamed until the
// connection closes: the client reads the body to its end.
func writeStream(conn net.Conn, contentType string) error {
	return writeHead(conn, 200, contentType, -1)
}
