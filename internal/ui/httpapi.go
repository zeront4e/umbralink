//go:build !nogui

package ui

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/httpapi"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/version"
)

func (a *App) initHTTPAPI(dir string) {
	a.closeHTTPAPI()

	reg := httpapi.NewRegistry()

	httpapi.RegisterStatusAction(reg, a.httpAPIStatus)
	a.registerSendServiceNotificationAction(reg)

	mgr, err := httpapi.OpenManager(httpapi.ManagerOptions{
		StorePath: filepath.Join(dir, "http-api.json"),
		LogPath:   filepath.Join(dir, "http-api-access.jsonl"),
		Registry:  reg,
		Version:   version.Version,
		Logger:    a.logger,
	})

	if err != nil {
		a.httpAPI = nil

		a.httpAPIErr = err

		if a.logger != nil {
			a.logger.Printf("HTTP API disabled: %v", err)
		}

		return
	}

	a.httpAPI = mgr

	a.httpAPIErr = nil

	mgr.Start()
}

func (a *App) closeHTTPAPI() {
	if a.httpAPI != nil {
		a.httpAPI.Close()

		a.httpAPI = nil
	}
}

func (a *App) repointHTTPAPI(dir string) {
	a.initHTTPAPI(dir)
}

func (a *App) httpAPIStatus(context.Context) (httpapi.GetStatusResponse, error) {
	a.mu.Lock()

	entries := append([]client.ServerEntry(nil), a.entries...)

	top := a.topo

	svcStatus := make(map[string]bool, len(a.svcStatus))

	for k, v := range a.svcStatus {
		svcStatus[k] = v
	}

	state := httpapi.ConnectionDisconnected

	var active *httpapi.ServerRef

	switch {
	case a.reconnecting:
		state = httpapi.ConnectionReconnecting
	case a.connecting:
		state = httpapi.ConnectionConnecting
	case a.cl != nil && a.connected != nil:
		state = httpapi.ConnectionConnected
	}

	if state == httpapi.ConnectionConnected || state == httpapi.ConnectionReconnecting {
		ref := a.sessionEntry

		if ref == nil {
			ref = a.connected
		}

		if ref != nil {
			active = &httpapi.ServerRef{ID: ref.ID, Name: ref.Name}
		}
	}

	selfName := a.opts.Name

	if a.identity != nil {
		selfName = a.identity.Name
	} else if a.cl != nil {
		selfName = a.cl.Name()
	}

	a.mu.Unlock()

	servers := make([]httpapi.ServerSummary, 0, len(entries))

	for _, e := range entries {
		servers = append(servers, httpapi.ServerSummary{
			ID:        e.ID,
			Name:      e.Name,
			Host:      e.Host,
			Port:      e.EffectivePort(),
			Connected: state == httpapi.ConnectionConnected && active != nil && active.ID == e.ID,
		})
	}

	peers := make([]httpapi.PeerSummary, 0, len(top.Peers))

	for _, p := range top.Peers {
		if !p.IsServer && p.ID == selfName {
			continue
		}

		kind := httpapi.PeerClient

		if p.IsServer {
			kind = httpapi.PeerServer
		}

		peer := httpapi.PeerSummary{
			Name:      p.ID,
			Kind:      kind,
			Connected: p.Online,
			LocalIP:   p.LocalIP,
			Services:  []httpapi.Service{},
		}

		if p.Online {
			for _, svc := range p.Services {
				peer.Services = append(peer.Services, clientAPIService(p.ID, svc, svcStatus))
			}
		}

		peers = append(peers, peer)
	}

	return httpapi.GetStatusResponse{
		Instance:    httpapi.InstanceInfo{Kind: httpapi.InstanceClient, Name: selfName},
		Version:     httpapi.VersionInfo{Version: version.Version},
		GeneratedAt: time.Now().UTC(),
		Client: &httpapi.ClientStatus{
			Connection: httpapi.ConnectionStatus{State: state, Server: active},
			Servers:    servers,
			Peers:      peers,
		},
	}, nil
}

func clientAPIService(peer string, svc protocol.Service, status map[string]bool) httpapi.Service {
	ports := make([]httpapi.ServicePort, 0, len(svc.Ports))

	for _, p := range svc.Ports {
		proto := httpapi.ProtocolTCP

		if strings.EqualFold(p.Protocol, "udp") {
			proto = httpapi.ProtocolUDP
		}

		ports = append(ports, httpapi.ServicePort{Protocol: proto, Port: p.Port})
	}

	reach := httpapi.ReachabilityUnknown

	if ok, known := status[peer+"/"+svc.Name]; known {
		if ok {
			reach = httpapi.ReachabilityReachable
		} else {
			reach = httpapi.ReachabilityUnreachable
		}
	}

	return httpapi.ServiceFromProtocol(svc.Name, svc.Description, svc.HTTP, ports, reach)
}
