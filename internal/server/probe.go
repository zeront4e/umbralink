package server

import (
	"time"

	"github.com/zeront4e/umbralink/internal/probe"
	"github.com/zeront4e/umbralink/internal/protocol"
)

// serviceProbeLoop periodically checks the reachability of the server's own
// local services and reports the result to every connected client. The
// interval is re-read from the active config each cycle, so runtime reloads
// take effect without a restart.
func (s *Server) serviceProbeLoop() {
	for {
		interval := s.snapshot().Server.EffectiveServiceProbeInterval()

		select {
		case <-s.closeCh:
			return
		case <-time.After(interval):
		}

		s.probeServerServices()
	}
}

// probeServerServices checks every configured service owned by the server and
// broadcasts a TypeServiceStatus for each service that can be checked. UDP
// ports cannot be verified and are ignored; a service with no checkable port
// reports no status (peers keep showing "unknown" for it).
func (s *Server) probeServerServices() {
	cfg := s.snapshot()

	serverName := cfg.Server.EffectiveName()

	for _, sc := range cfg.ServicesForOwner(serverName) {
		ports := make([]probe.Port, 0, len(sc.Ports))

		for _, p := range sc.Ports {
			ports = append(ports, probe.Port{Port: p.Port, Protocol: p.Protocol})
		}

		reachable, checkable := probe.CheckService(sc.EffectiveListenAddress(), ports)

		if !checkable {
			continue
		}

		st := protocol.ServiceStatus{Peer: serverName, Service: sc.Name, Reachable: reachable}

		// Change-throttled: see statusfeed.go.
		s.publishServiceStatus(st)
	}
}
