//go:build !nogui

package ui

import (
	"context"
	"testing"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/httpapi"
	"github.com/zeront4e/umbralink/internal/protocol"
)

func TestHTTPAPIStatusClientSnapshot(t *testing.T) {
	entry := client.ServerEntry{ID: "s1", Name: "Home", Host: "vpn.example.com", Port: 9443}

	a := &App{
		entries:      []client.ServerEntry{entry},
		connected:    &client.ServerEntry{ID: "s1", Name: "Home", Host: "vpn.example.com", Port: 9443},
		sessionEntry: &client.ServerEntry{ID: "s1", Name: "Home", Host: "vpn.example.com", Port: 9443},
		cl:           &client.Client{},
		identity:     &client.Identity{Name: "alice"},
		topo: protocol.Topology{Peers: []protocol.Peer{
			{ID: "server", IsServer: true, Online: true, LocalIP: "127.0.42.1", Services: []protocol.Service{{Name: "web", HTTP: true, Ports: []protocol.ServicePort{{Port: 80, Protocol: "tcp"}}}}},
			{ID: "alice", Online: true, LocalIP: "127.0.42.2"},
			{ID: "bob", Online: true, LocalIP: "127.0.42.3", Services: []protocol.Service{{Name: "ssh", Ports: []protocol.ServicePort{{Port: 22, Protocol: "tcp"}}}}},
			{ID: "offline", Online: false, LocalIP: "127.0.42.4"},
		}},
		svcStatus: map[string]bool{"server/web": true, "bob/ssh": false},
	}

	got, err := a.httpAPIStatus(context.Background())

	if err != nil {
		t.Fatal(err)
	}

	if got.Instance.Kind != httpapi.InstanceClient || got.Client == nil || got.Server != nil {
		t.Fatalf("unexpected role payload: %+v", got)
	}

	if got.Client.Connection.State != httpapi.ConnectionConnected || got.Client.Connection.Server == nil || got.Client.Connection.Server.ID != "s1" {
		t.Fatalf("connection wrong: %+v", got.Client.Connection)
	}

	if len(got.Client.Servers) != 1 || !got.Client.Servers[0].Connected || got.Client.Servers[0].Port != 9443 {
		t.Fatalf("servers wrong: %+v", got.Client.Servers)
	}

	if len(got.Client.Peers) != 3 {
		t.Fatalf("self peer was not filtered: %+v", got.Client.Peers)
	}

	if got.Client.Peers[0].Name != "server" || got.Client.Peers[0].Kind != httpapi.PeerServer || got.Client.Peers[0].Services[0].Reachability != httpapi.ReachabilityReachable {
		t.Fatalf("server peer wrong: %+v", got.Client.Peers[0])
	}

	if got.Client.Peers[1].Services[0].Reachability != httpapi.ReachabilityUnreachable {
		t.Fatalf("bob reachability wrong: %+v", got.Client.Peers[1])
	}

	if got.Client.Peers[2].Connected || got.Client.Peers[2].LocalIP != "127.0.42.4" {
		t.Fatalf("offline peer wrong: %+v", got.Client.Peers[2])
	}
}
