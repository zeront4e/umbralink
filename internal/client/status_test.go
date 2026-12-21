package client

import (
	"testing"
	"time"
)

// TestStatusShouldSendThrottles is the idle-traffic guard for the client's
// reachability reports: an unchanged result is only re-sent once the refresh
// window elapsed, while a change goes out immediately.
func TestStatusShouldSendThrottles(t *testing.T) {
	cl := newKeeperTestClient()

	if !cl.statusShouldSend("alice/api", true) {
		t.Fatal("the first status must be sent")
	}

	if cl.statusShouldSend("alice/api", true) {
		t.Fatal("an unchanged status was sent again")
	}

	if !cl.statusShouldSend("alice/api", false) {
		t.Fatal("a changed status must be sent immediately")
	}

	// Pretend the last send is old: the refresh must go out.
	cl.probeMu.Lock()
	cl.probeSent["alice/api"] = probeRecord{reachable: false, sentAt: time.Now().Add(-2 * statusProbeRefresh)}
	cl.probeMu.Unlock()

	if !cl.statusShouldSend("alice/api", false) {
		t.Fatal("the periodic refresh was not sent")
	}

	// A different service has its own record.
	if !cl.statusShouldSend("alice/web", false) {
		t.Fatal("a new service's first status must be sent")
	}
}
