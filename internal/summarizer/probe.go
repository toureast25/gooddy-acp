// Probing a port is how the provider tells its own summarizer from a foreign
// process that happens to hold the same port: only the first one answers
// /health with the service name.
package summarizer

import (
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// Probe asks the endpoint on port whether it is the gooddy summarizer.
func Probe(port int, timeout time.Duration) (bool, error) {
	if port <= 0 {
		return false, fmt.Errorf("port %d is not valid", port)
	}
	address := fmt.Sprintf("127.0.0.1:%d", port)
	conn, err := net.DialTimeout("tcp", address, timeout)
	if err != nil {
		return false, fmt.Errorf("nothing listens on %s: %w", address, err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return false, err
	}
	request := "GET /health HTTP/1.1\r\nHost: " + address + "\r\nAccept: application/json\r\nConnection: close\r\n\r\n"
	if _, err := io.WriteString(conn, request); err != nil {
		return false, err
	}
	answer, err := io.ReadAll(conn)
	if err != nil {
		return false, err
	}
	text := string(answer)
	if !strings.Contains(text, " 200") {
		return false, fmt.Errorf("%s answered %q to /health", address, firstLineOf(text))
	}
	return strings.Contains(text, serviceName), nil
}

func firstLineOf(text string) string {
	if index := strings.IndexAny(text, "\r\n"); index >= 0 {
		return text[:index]
	}
	if len(text) > 80 {
		return text[:80]
	}
	return text
}
