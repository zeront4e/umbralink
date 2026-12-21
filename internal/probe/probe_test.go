package probe

import (
	"net"
	"testing"
)

// freePort returns a local TCP port that is (almost certainly) not listening.
func freePort(t *testing.T) int {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	port := ln.Addr().(*net.TCPAddr).Port

	_ = ln.Close()

	return port
}

func TestCheckServiceTCPReachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	defer ln.Close()

	port := ln.Addr().(*net.TCPAddr).Port

	reachable, checkable := CheckService("127.0.0.1", []Port{{Port: port, Protocol: "tcp"}})

	if !checkable {
		t.Fatal("expected checkable")
	}

	if !reachable {
		t.Fatal("expected reachable")
	}
}

func TestCheckServiceTCPUnreachable(t *testing.T) {
	reachable, checkable := CheckService("127.0.0.1", []Port{{Port: freePort(t), Protocol: "tcp"}})

	if !checkable {
		t.Fatal("expected checkable")
	}

	if reachable {
		t.Fatal("expected unreachable")
	}
}

func TestCheckServiceUDPOnlyIsNotCheckable(t *testing.T) {
	reachable, checkable := CheckService("127.0.0.1", []Port{{Port: freePort(t), Protocol: "udp"}})

	if checkable {
		t.Fatal("UDP-only service must not be checkable")
	}

	if reachable {
		t.Fatal("expected not reachable")
	}
}

func TestCheckServiceMixedPorts(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	defer ln.Close()

	upPort := ln.Addr().(*net.TCPAddr).Port

	// Both TCP ports up, one UDP port: reachable.
	reachable, checkable := CheckService("127.0.0.1", []Port{
		{Port: upPort, Protocol: "tcp"},
		{Port: upPort, Protocol: "udp"},
	})

	if !checkable || !reachable {
		t.Fatalf("up+udp: reachable=%v checkable=%v", reachable, checkable)
	}

	// One TCP up, one TCP down: unreachable.
	reachable, checkable = CheckService("127.0.0.1", []Port{
		{Port: upPort, Protocol: "tcp"},
		{Port: freePort(t), Protocol: "tcp"},
	})

	if !checkable || reachable {
		t.Fatalf("up+down: reachable=%v checkable=%v", reachable, checkable)
	}
}
