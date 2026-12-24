//go:build !nogui

package ui

import (
	"testing"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/shortcut"
)

func shortcutTestApp() *App {
	a := &App{
		entries: []client.ServerEntry{{ID: "s1", Name: "One"}, {ID: "s2", Name: "Two"}},
		mySvcs:  []protocol.Service{{Name: "local"}},
		topo: protocol.Topology{Peers: []protocol.Peer{
			{ID: "server", IsServer: true, Online: true, Services: []protocol.Service{{Name: "web"}}},
			{ID: "peer1", Online: true, Key: "key-1", Services: []protocol.Service{{Name: "docs"}}},
			{ID: "peer2", Online: false, Key: "key-2", Services: []protocol.Service{{Name: "api"}}},
		}},
	}
	return a
}

func TestShortcutAccessLocalDoesNotNeedConnection(t *testing.T) {
	a := shortcutTestApp()
	if got := a.shortcutAccessState(shortcut.ServiceRef{Local: true, Service: "local"}).kind; got != accessOK {
		t.Fatalf("local service state = %v", got)
	}
	if got := a.shortcutAccessState(shortcut.ServiceRef{Local: true, Service: "gone"}).kind; got != accessLocalMissing {
		t.Fatalf("missing local service state = %v", got)
	}
}

func TestShortcutAccessRequiresMatchingServerAndLiveTopology(t *testing.T) {
	a := shortcutTestApp()
	ref := shortcut.ServiceRef{ServerID: "s1", PeerID: "peer1", PeerKey: "key-1", Service: "docs"}

	if got := a.shortcutAccessState(ref).kind; got != accessNotConnected {
		t.Fatalf("disconnected state = %v", got)
	}

	a.cl = &client.Client{}
	a.connected = &a.entries[0]
	if got := a.shortcutAccessState(ref).kind; got != accessOK {
		t.Fatalf("connected accessible state = %v", got)
	}

	a.topo.Peers[1].Key = "key-rotated"
	if got := a.shortcutAccessState(ref).kind; got != accessKeyChanged {
		t.Fatalf("changed key state = %v", got)
	}

	a.topo.Peers[1].Key = "key-1"
	if got := a.shortcutAccessState(shortcut.ServiceRef{ServerID: "s1", PeerID: "peer2", PeerKey: "key-2", Service: "api"}).kind; got != accessOwnerOffline {
		t.Fatalf("offline owner state = %v", got)
	}

	if got := a.shortcutAccessState(shortcut.ServiceRef{ServerID: "s1", PeerID: "peer1", PeerKey: "key-1", Service: "removed"}).kind; got != accessMissingService {
		t.Fatalf("removed service state = %v", got)
	}
}

func TestShortcutAccessDistinguishesOtherServerAndReconnect(t *testing.T) {
	a := shortcutTestApp()
	ref := shortcut.ServiceRef{ServerID: "s1", IsServer: true, Service: "web"}

	a.cl = &client.Client{}
	a.connected = &a.entries[1]
	state := a.shortcutAccessState(ref)
	if state.kind != accessOtherServer || state.entry == nil || state.other != "Two" {
		t.Fatalf("other server state = %+v", state)
	}

	a.cl = nil
	a.connected = nil
	a.reconnecting = true
	a.sessionEntry = &a.entries[0]
	if got := a.shortcutAccessState(ref).kind; got != accessConnecting {
		t.Fatalf("reconnecting state = %v", got)
	}

	a.reconnecting = false
	if got := a.shortcutAccessState(ref).kind; got != accessNotConnected {
		t.Fatalf("stopped session state = %v", got)
	}
}
