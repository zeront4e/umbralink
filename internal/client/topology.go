package client

import (
	"regexp"

	"github.com/zeront4e/umbralink/internal/protocol"
)

var topologyPeerNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

const (
	maxTopologyServices = 256
	maxTopologyPorts    = 32
)

// sanitizeTopology bounds and deduplicates a server-supplied topology before
// it reaches trust recording, listener binding or the UI. Duplicate peer IDs
// used to bypass the unique-peer cap, and unbounded services/ports amplified
// client work for every topology update.
func sanitizeTopology(top protocol.Topology) protocol.Topology {
	out := protocol.Topology{Subnet: top.Subnet}

	seen := make(map[string]bool, len(top.Peers))

	for _, p := range top.Peers {
		if len(seen) >= maxTopologyPeers {
			break
		}

		if !topologyPeerNameRe.MatchString(p.ID) || seen[p.ID] {
			continue
		}

		seen[p.ID] = true

		if len(p.Services) > maxTopologyServices {
			p.Services = p.Services[:maxTopologyServices]
		}

		for i := range p.Services {
			if len(p.Services[i].Ports) > maxTopologyPorts {
				p.Services[i].Ports = p.Services[i].Ports[:maxTopologyPorts]
			}
		}

		out.Peers = append(out.Peers, p)
	}

	return out
}
