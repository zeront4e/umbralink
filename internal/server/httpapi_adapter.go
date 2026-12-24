package server

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zeront4e/umbralink/internal/httpapi"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/version"
)

func (s *Server) startHTTPAPI() {
	s.httpAPI.Start()
}

func (s *Server) initHTTPAPI() {
	if s.opts.ConfigPath == "" {
		// In-memory only (tests and embedded use without a config file), so
		// constructing a server never writes to the working directory.
		return
	}

	dir := filepath.Dir(s.opts.ConfigPath)

	reg := httpapi.NewRegistry()

	httpapi.RegisterStatusAction(reg, s.httpAPIStatus)

	mgr, err := httpapi.OpenManager(httpapi.ManagerOptions{
		StorePath: filepath.Join(dir, "http-api.json"),
		LogPath:   filepath.Join(dir, "http-api-access.jsonl"),
		Registry:  reg,
		Version:   version.Version,
		Logger:    s.log,
	})

	if err != nil {
		s.httpAPIErr = err

		s.log.Printf("HTTP API disabled: %v", err)

		return
	}

	s.httpAPI = mgr
}

// httpAPIStatus is a read-only snapshot for get-status. It takes the state
// lock only to copy values, and never touches session activity.
func (s *Server) httpAPIStatus(context.Context) (httpapi.GetStatusResponse, error) {
	s.state.mu.RLock()

	cfg := s.state.cfg

	serverName := cfg.Server.EffectiveName()

	serverServices := servicesFor(serverName, cfg, s.state.announced[serverName])

	clientServices := make(map[string][]protocol.Service, len(cfg.Clients))

	connected := make(map[string]bool, len(cfg.Clients))

	for _, c := range cfg.Clients {
		if _, ok := s.state.live[c.Name]; ok {
			connected[c.Name] = true

			clientServices[c.Name] = servicesFor(c.Name, cfg, s.state.announced[c.Name])
		}
	}

	s.state.mu.RUnlock()

	s.statusMu.Lock()

	statuses := make(map[string]bool, len(s.statusCache))

	for _, entry := range s.statusCache {
		statuses[entry.status.Peer+"\x00"+entry.status.Service] = entry.status.Reachable
	}

	s.statusMu.Unlock()

	serverName2 := serverName

	serverView := make([]httpapi.Service, 0, len(serverServices))

	for _, svc := range serverServices {
		serverView = append(serverView, serverAPIService(serverName2, svc, statuses))
	}

	names := make([]string, 0, len(cfg.Clients))

	for _, c := range cfg.Clients {
		names = append(names, c.Name)
	}

	sort.Strings(names)

	clients := make([]httpapi.ClientSummary, 0, len(names))

	for _, name := range names {
		c := cfg.ClientByName(name)

		summary := httpapi.ClientSummary{Name: name, LocalIP: c.LocalIP, Connected: connected[name], Services: []httpapi.Service{}}

		if summary.Connected {
			for _, svc := range clientServices[name] {
				summary.Services = append(summary.Services, serverAPIService(name, svc, statuses))
			}
		}

		clients = append(clients, summary)
	}

	return httpapi.GetStatusResponse{
		Instance:    httpapi.InstanceInfo{Kind: httpapi.InstanceServer, Name: serverName},
		Version:     httpapi.VersionInfo{Version: version.Version},
		GeneratedAt: time.Now().UTC(),
		Server: &httpapi.ServerStatus{
			Services: serverView,
			Clients:  clients,
		},
	}, nil
}

func serverAPIService(owner string, svc protocol.Service, statuses map[string]bool) httpapi.Service {
	ports := make([]httpapi.ServicePort, 0, len(svc.Ports))

	for _, p := range svc.Ports {
		proto := httpapi.ProtocolTCP

		if strings.EqualFold(p.Protocol, "udp") {
			proto = httpapi.ProtocolUDP
		}

		ports = append(ports, httpapi.ServicePort{Protocol: proto, Port: p.Port})
	}

	reach := httpapi.ReachabilityUnknown

	if ok, known := statuses[owner+"\x00"+svc.Name]; known {
		if ok {
			reach = httpapi.ReachabilityReachable
		} else {
			reach = httpapi.ReachabilityUnreachable
		}
	}

	return httpapi.ServiceFromProtocol(svc.Name, svc.Description, svc.HTTP, ports, reach)
}
