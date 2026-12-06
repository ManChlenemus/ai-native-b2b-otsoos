package sandbox

import (
	"net"
	"strings"
	"testing"
)

func TestCloseStreamInput(t *testing.T) {
	conn, peer := net.Pipe()
	defer conn.Close()
	defer peer.Close()

	if err := closeStreamInput(conn); err == nil || !strings.Contains(err.Error(), "CloseWrite") {
		t.Fatalf("closeStreamInput error = %v, want unsupported CloseWrite", err)
	}
}
