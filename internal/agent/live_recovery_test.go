package agent

import (
	"errors"
	"testing"
)

// A dead DevTools connection is the one failure a fresh Chrome can fix: the
// turn was lost once to "An existing connection was forcibly closed" after the
// person closed the browser, and every later call on that socket failed too.
func TestIsTransportErrorRecognisesADeadConnection(t *testing.T) {
	dead := []error{
		errors.New("write tcp 127.0.0.1:49568->127.0.0.1:9222: wsasend: An existing connection was forcibly closed by the remote host."),
		errors.New("cdp connection closed"),
		errors.New("read tcp 127.0.0.1:50000->127.0.0.1:9222: wsarecv: An existing connection was forcibly closed by the remote host."),
		errors.New("dial tcp 127.0.0.1:9222: connectex: No connection could be made because the target machine actively refused it."),
	}
	for _, err := range dead {
		if !isTransportError(err) {
			t.Fatalf("isTransportError(%v) = false, want true", err)
		}
	}
	alive := []error{
		errors.New("Google AI Mode did not finish within 4m0s"),
		errors.New("Google AI Mode returned an empty answer"),
		nil,
	}
	for _, err := range alive {
		if isTransportError(err) {
			t.Fatalf("isTransportError(%v) = true, want false", err)
		}
	}
}
