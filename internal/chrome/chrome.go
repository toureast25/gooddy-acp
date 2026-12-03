// Package chrome finds a Chrome or Edge executable and the DevTools endpoint it
// exposes. The endpoint is read with a plain HTTP/1.1 request over a TCP socket:
// pulling in net/http would drag TLS and the whole client stack into the binary
// for one small GET on loopback.
package chrome

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DebuggerURL reads the browser-level DevTools endpoint from a running Chrome.
func DebuggerURL(port int, timeout time.Duration) (string, error) {
	address := fmt.Sprintf("127.0.0.1:%d", port)
	conn, err := net.DialTimeout("tcp", address, timeout)
	if err != nil {
		return "", fmt.Errorf("chrome is not listening on %s: %w", address, err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return "", err
	}
	request := "GET /json/version HTTP/1.1\r\nHost: " + address +
		"\r\nAccept: application/json\r\nConnection: close\r\n\r\n"
	if _, err := conn.Write([]byte(request)); err != nil {
		return "", err
	}
	body, err := readResponse(bufio.NewReader(conn))
	if err != nil {
		return "", err
	}
	endpoint := jsonString(body, "webSocketDebuggerUrl")
	if endpoint == "" {
		return "", fmt.Errorf("chrome returned no webSocketDebuggerUrl on port %d", port)
	}
	return endpoint, nil
}

func readResponse(reader *bufio.Reader) ([]byte, error) {
	status, err := reader.ReadString('\n')
	if err != nil {
		return nil, err
	}
	if !strings.Contains(status, " 200") {
		return nil, fmt.Errorf("chrome answered %q on /json/version", strings.TrimSpace(status))
	}
	length := -1
	chunked := false
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "content-length":
			if parsed, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
				length = parsed
			}
		case "transfer-encoding":
			chunked = strings.Contains(strings.ToLower(value), "chunked")
		}
	}
	if chunked {
		return readChunked(reader)
	}
	if length >= 0 {
		body := make([]byte, length)
		if _, err := io.ReadFull(reader, body); err != nil {
			return nil, err
		}
		return body, nil
	}
	return io.ReadAll(reader)
}

func readChunked(reader *bufio.Reader) ([]byte, error) {
	var body []byte
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}
		size, err := strconv.ParseInt(strings.TrimSpace(strings.Split(line, ";")[0]), 16, 64)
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

// jsonString reads one string field out of a small JSON object without a JSON
// decoder: the DevTools answer is a flat object of plain strings.
func jsonString(body []byte, field string) string {
	text := string(body)
	needle := `"` + field + `"`
	index := strings.Index(text, needle)
	if index < 0 {
		return ""
	}
	rest := text[index+len(needle):]
	colon := strings.IndexByte(rest, ':')
	if colon < 0 {
		return ""
	}
	rest = strings.TrimLeft(rest[colon+1:], " \t\r\n")
	if rest == "" || rest[0] != '"' {
		return ""
	}
	var value strings.Builder
	for index := 1; index < len(rest); index++ {
		switch rest[index] {
		case '"':
			return value.String()
		case '\\':
			index++
			if index >= len(rest) {
				return value.String()
			}
			switch rest[index] {
			case 'n':
				value.WriteByte('\n')
			case 't':
				value.WriteByte('\t')
			case 'r':
				value.WriteByte('\r')
			case 'u':
				if index+4 < len(rest) {
					if code, err := strconv.ParseUint(rest[index+1:index+5], 16, 32); err == nil {
						value.WriteRune(rune(code))
						index += 4
					}
				}
			default:
				value.WriteByte(rest[index])
			}
		default:
			value.WriteByte(rest[index])
		}
	}
	return value.String()
}

// FindExecutable returns the first Chrome or Edge on this machine.
func FindExecutable() string {
	candidates := []string{
		os.Getenv("GOODDY_CHROME_PATH"),
		filepath.Join(os.Getenv("ProgramFiles"), `Google\Chrome\Application\chrome.exe`),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), `Google\Chrome\Application\chrome.exe`),
		filepath.Join(os.Getenv("LOCALAPPDATA"), `Google\Chrome\Application\chrome.exe`),
		filepath.Join(os.Getenv("ProgramFiles"), `Microsoft\Edge\Application\msedge.exe`),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), `Microsoft\Edge\Application\msedge.exe`),
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	for _, name := range []string{"chrome", "chrome.exe", "msedge", "msedge.exe"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}
