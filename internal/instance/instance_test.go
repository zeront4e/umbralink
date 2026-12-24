package instance

import (
	"encoding/json"
	"net"
	"os"
	"testing"
	"time"
)

func TestSecondOwnerForwardsActivations(t *testing.T) {
	profile := t.TempDir()

	first, err := Acquire(profile)
	if err != nil || first == nil {
		t.Fatalf("first Acquire = %v, %v", first, err)
	}
	defer first.Close()

	second, err := Acquire(profile)
	if err != nil {
		t.Fatal(err)
	}
	if second != nil {
		second.Close()
		t.Fatal("second Acquire unexpectedly became owner")
	}

	done := make(chan error, 1)
	go func() { done <- Forward(profile, "0123456789abcdef0123456789abcdef") }()

	select {
	case id := <-first.Requests:
		if id != "0123456789abcdef0123456789abcdef" {
			t.Fatalf("forwarded id = %q", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for forwarded activation")
	}

	if err := <-done; err != nil {
		t.Fatalf("Forward: %v", err)
	}
}

func TestInvalidTokenIsIgnored(t *testing.T) {
	profile := t.TempDir()
	owner, err := Acquire(profile)
	if err != nil || owner == nil {
		t.Fatalf("Acquire = %v, %v", owner, err)
	}
	defer owner.Close()

	data, err := os.ReadFile(owner.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	var ep endpointFile
	if err := json.Unmarshal(data, &ep); err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", ep.Address)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(conn).Encode(wireMessage{Token: "wrong", ID: "0123456789abcdef0123456789abcdef"}); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()

	select {
	case id := <-owner.Requests:
		t.Fatalf("unexpected request %q", id)
	case <-time.After(200 * time.Millisecond):
	}
}
