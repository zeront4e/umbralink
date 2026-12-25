package server

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
)

// state is the shared server state, guarded by mu.
type state struct {
	mu        sync.RWMutex
	cfg       *config.File
	live      map[string]*session
	announced map[string][]protocol.Service // per client: last ServiceAnnounce
}

// snapshot returns the currently active config.
func (s *Server) snapshot() *config.File {
	s.state.mu.RLock()
	defer s.state.mu.RUnlock()
	return s.state.cfg
}

// servicesFor merges configured services (owner == peer) with the peer's last
// dynamic announcement. Announced services replace configured ones with the
// same name and may add new services. The caller must hold state.mu.
func servicesFor(peer string, cfg *config.File, announced []protocol.Service) []protocol.Service {
	byName := make(map[string]protocol.Service)

	order := make([]string, 0)

	for _, sc := range cfg.ServicesForOwner(peer) {
		svc := toProtocolService(sc)

		if _, exists := byName[svc.Name]; !exists {
			order = append(order, svc.Name)
		}

		byName[svc.Name] = svc
	}

	for _, svc := range announced {
		prev, exists := byName[svc.Name]

		if exists {
			// The configured service's port list is authoritative: an
			// announcement must not be able to add or replace ports that the
			// server administrator did not configure. Descriptive metadata
			// may still refresh from an announcement, but a bare announcement
			// (no icon/description) must not wipe metadata configured on the
			// server (for example the service icon uploaded in the server UI).
			svc.Ports = prev.Ports

			if svc.Icon == "" {
				svc.Icon = prev.Icon
			}

			if svc.Description == "" {
				svc.Description = prev.Description
			}
		} else {
			order = append(order, svc.Name)
		}

		byName[svc.Name] = svc
	}

	out := make([]protocol.Service, 0, len(byName))

	for _, name := range order {
		out = append(out, byName[name])
	}

	return out
}

func toProtocolService(sc config.ServiceConfig) protocol.Service {
	svc := protocol.Service{
		Name:        sc.Name,
		Description: sc.Description,
		Icon:        sc.Icon,
		HTTP:        sc.HTTP,
	}

	for _, p := range sc.Ports {
		svc.Ports = append(svc.Ports, protocol.ServicePort{Port: p.Port, Protocol: p.Protocol})
	}

	return svc
}

// accessForLocked returns the access policy of a service: the config entry
// for owner/name if present, otherwise owner-only. Empty/omitted access means
// owner-only too: exposing a service to other peers always requires an
// explicit `access: all` or an explicit client list. A service that a client
// announces dynamically and that has no config entry defaults to being
// reachable only by its owner. The owner can always reach its own services
// (canAccess allows peer==client). The caller must hold state.mu.
func accessForLocked(cfg *config.File, owner, service string) config.Access {
	for _, sc := range cfg.ServicesForOwner(owner) {
		if sc.Name == service {
			return sc.Access
		}
	}

	return config.Access{Clients: []string{owner}}
}

// Announce validation limits. A client's dynamic service announcement is
// copied verbatim into the topology broadcast to every other client, so its
// size is bounded to keep the topology (and every broadcast of it) bounded.
// Names are additionally checked against the same rules as configured names.
const (
	// maxAnnouncedServices bounds how many services one client may announce.
	maxAnnouncedServices = 64
	// maxAnnouncedPorts bounds the ports per announced service.
	maxAnnouncedPorts = 32
	// maxAnnouncedIconBytes bounds the base64 icon payload per service
	// (1.5 MiB, same as config.MaxIconBytes) so a single client cannot push
	// unbounded data into every topology.
	maxAnnouncedIconBytes = config.MaxIconBytes
	// maxAnnouncedTotalIconBytes bounds all icons of one announcement
	// together (6 MiB), keeping a single client from filling the frame.
	maxAnnouncedTotalIconBytes = 6 << 20
	// maxAnnouncedDescription bounds the human-readable description length.
	maxAnnouncedDescription = 256
	// maxFleetIconBytes bounds the announced icons across ALL clients
	// together (64 MiB). The topology - carrying every client's icons - is
	// re-marshaled and re-sent to every peer on each broadcast, so the
	// fleet total (not just one client's share) bounds the memory and
	// bandwidth a fleet of cooperating clients can force.
	maxFleetIconBytes = 64 << 20
)

// validateAnnounce checks a client's dynamic service announcement before it
// is accepted. It enforces the same naming rules as configured services and
// caps the announcement's size (number of services, ports per service, icon
// and description lengths) so a single client cannot inflate the topology
// broadcast to every peer. It returns a descriptive error on the first
// violation.
func validateAnnounceShape(owner string, services []protocol.Service) error {
	if len(services) > maxAnnouncedServices {
		return fmt.Errorf("too many services (%d > %d)", len(services), maxAnnouncedServices)
	}

	seen := make(map[string]bool, len(services))

	totalIconBytes := 0

	for _, svc := range services {
		if err := config.ValidateName(svc.Name); err != nil {
			return err
		}

		if seen[svc.Name] {
			return fmt.Errorf("duplicate service %q", svc.Name)
		}

		seen[svc.Name] = true

		if len(svc.Description) > maxAnnouncedDescription {
			return fmt.Errorf("service %q: description too long", svc.Name)
		}

		if len(svc.Icon) > maxAnnouncedIconBytes {
			return fmt.Errorf("service %q: icon too large", svc.Name)
		}

		totalIconBytes += len(svc.Icon)

		if totalIconBytes > maxAnnouncedTotalIconBytes {
			return fmt.Errorf("announced icons too large (%d > %d bytes)", totalIconBytes, maxAnnouncedTotalIconBytes)
		}

		if len(svc.Ports) > maxAnnouncedPorts {
			return fmt.Errorf("service %q: too many ports (%d > %d)", svc.Name, len(svc.Ports), maxAnnouncedPorts)
		}

		portSeen := make(map[string]bool, len(svc.Ports))

		for _, p := range svc.Ports {
			if p.Port < 1 || p.Port > 65535 {
				return fmt.Errorf("service %q: invalid port %d", svc.Name, p.Port)
			}

			proto := strings.ToLower(strings.TrimSpace(p.Protocol))

			switch proto {
			case "tcp", "udp":
			default:
				return fmt.Errorf("service %q: invalid protocol %q (want tcp or udp)", svc.Name, p.Protocol)
			}

			key := fmt.Sprintf("%d/%s", p.Port, proto)

			if portSeen[key] {
				return fmt.Errorf("service %q: duplicate port %s", svc.Name, key)
			}

			portSeen[key] = true
		}
	}

	return nil
}

// validateAnnounce checks a client's dynamic service announcement before it
// is accepted. The cheap shape limits must already have been checked before
// icon normalization (see validateAnnounceShape). This final pass validates
// the normalized PNG icons and the post-normalization total icon budget.
func validateAnnounce(owner string, services []protocol.Service) error {
	if err := validateAnnounceShape(owner, services); err != nil {
		return err
	}

	totalIconBytes := 0

	for _, svc := range services {
		// Reject oversized dimensions (a tiny PNG can decode to gigabytes)
		// and invalid images before they reach every client's decoder.
		if err := config.ValidateIcon(svc.Icon); err != nil {
			return fmt.Errorf("service %q: %w", svc.Name, err)
		}

		totalIconBytes += len(svc.Icon)

		if totalIconBytes > maxAnnouncedTotalIconBytes {
			return fmt.Errorf("announced icons too large (%d > %d bytes)", totalIconBytes, maxAnnouncedTotalIconBytes)
		}
	}

	return nil
}

// normalizeAnnounceIcons decodes and normalizes announced icons to <=512px
// PNGs within the icon limits and normalizes port protocol strings before
// validation/storage/forwarding. Call validateAnnounceShape first so the
// potentially expensive image work is bounded by the cheap limits.
func normalizeAnnounceIcons(services []protocol.Service) ([]protocol.Service, error) {
	out := make([]protocol.Service, len(services))

	copy(out, services)

	for i := range out {
		if len(out[i].Ports) > 0 {
			ports := make([]protocol.ServicePort, len(out[i].Ports))

			for j, p := range out[i].Ports {
				ports[j] = protocol.ServicePort{
					Port:     p.Port,
					Protocol: strings.ToLower(strings.TrimSpace(p.Protocol)),
				}
			}

			out[i].Ports = ports
		}

		if strings.TrimSpace(out[i].Icon) == "" {
			out[i].Icon = ""
			continue
		}

		norm, err := config.NormalizeIconBase64(out[i].Icon)

		if err != nil {
			return nil, fmt.Errorf("service %q: %w", out[i].Name, err)
		}

		out[i].Icon = norm
	}

	return out, nil
}

// fitsFleetIconBudgetLocked reports whether accepting the client's new
// announcement keeps the total announced icon bytes across all clients within
// the given budget (the fleet budget for production callers). The announcer's
// previous announcement is replaced, not added to. The caller must hold
// state.mu.
func fitsFleetIconBudgetLocked(announced map[string][]protocol.Service, announcer string, services []protocol.Service, limit int) bool {
	total := 0

	for name, svcs := range announced {
		if name == announcer {
			continue
		}

		for _, svc := range svcs {
			total += len(svc.Icon)
		}
	}

	for _, svc := range services {
		total += len(svc.Icon)
	}

	return total <= limit
}

// fitsFleetIconBudget reports whether the client's new announcement keeps the
// total announced icon bytes across all clients within the fleet budget.
func (s *Server) fitsFleetIconBudget(announcer string, services []protocol.Service) bool {
	s.state.mu.RLock()

	defer s.state.mu.RUnlock()

	return fitsFleetIconBudgetLocked(s.state.announced, announcer, services, maxFleetIconBytes)
}

// canReportStatus reports whether the client may report the reachability
// named by st. Only the reported peer itself may do so (its probe loop reports
// its own services), and only for peers that actually exist in the mesh. The
// report is broadcast to every other client verbatim, so an unchecked report
// would let any client spoof another peer's service status in every UI. The
// server's own status is broadcast directly by its probe loop (it does not go
// through this gate).
func (s *Server) canReportStatus(client string, st protocol.ServiceStatus) bool {
	if err := config.ValidateName(st.Service); err != nil {
		return false
	}

	s.state.mu.RLock()

	defer s.state.mu.RUnlock()

	cfg := s.state.cfg

	// The reported peer must be a real member of the mesh (the server or a
	// configured client).
	if st.Peer != cfg.Server.EffectiveName() && cfg.ClientByName(st.Peer) == nil {
		return false
	}

	// Only the reported peer itself may report its status. The report is
	// broadcast verbatim to every UI, so allowing a client to name a
	// different peer here would let it spoof that peer's service status.
	if client != st.Peer {
		return false
	}

	// The service must actually exist for that peer: otherwise a client could
	// publish arbitrary names under its own identity and fill/evict the
	// status cache (and leak them to every UI).
	_, ok := findServiceByName(servicesFor(st.Peer, cfg, s.state.announced[st.Peer]), st.Service)

	return ok
}

// findService returns the service exposing the given port/protocol.
func findService(services []protocol.Service, port int, proto string) (protocol.Service, bool) {
	proto = strings.ToLower(strings.TrimSpace(proto))

	for _, svc := range services {
		for _, p := range svc.Ports {
			if p.Port == port && strings.EqualFold(strings.TrimSpace(p.Protocol), proto) {
				return svc, true
			}
		}
	}

	return protocol.Service{}, false
}

// authorizeTarget checks access and resolves the local listen address for a
// server-owned target under one state snapshot, so a config reload cannot
// change the access policy or listen address between the check and the dial.
func (s *Server) authorizeTarget(client, peer string, port int, proto string) (allowed bool, isServer bool, serverAddr string) {
	s.state.mu.RLock()

	defer s.state.mu.RUnlock()

	cfg := s.state.cfg

	svc, ok := findService(servicesFor(peer, cfg, s.state.announced[peer]), port, proto)

	if !ok {
		return false, false, ""
	}

	if client != peer && !accessForLocked(cfg, peer, svc.Name).Allows(client) {
		return false, false, ""
	}

	if peer == cfg.Server.EffectiveName() {
		return true, true, serviceListenAddressLocked(cfg, peer, port, proto)
	}

	return true, false, ""
}

// canAccess reports whether client may reach the given port/protocol of the
// given peer. It is enforced on the data path so a client cannot tunnel
// through services it was not granted.
func (s *Server) canAccess(client, peer string, port int, proto string) bool {
	allowed, _, _ := s.authorizeTarget(client, peer, port, proto)

	return allowed
}

// buildTopology computes the complete peer view for one client: the server
// itself, every configured client, and the services the client may reach.
func (s *Server) buildTopology(forClient string) protocol.Topology {
	s.state.mu.RLock()

	defer s.state.mu.RUnlock()

	return s.buildTopologyLocked(forClient)
}

// buildTopologyLocked computes the topology while the caller holds
// state.mu.
func (s *Server) buildTopologyLocked(forClient string) protocol.Topology {
	cfg := s.state.cfg

	serverName := cfg.Server.EffectiveName()

	top := protocol.Topology{Subnet: cfg.Server.EffectiveSubnet()}

	// The server itself, always online.
	serverPeer := protocol.Peer{
		ID:       serverName,
		LocalIP:  cfg.Server.EffectiveLocalIP(),
		IsServer: true,
		Online:   true,
	}

	for _, svc := range servicesFor(serverName, cfg, s.state.announced[serverName]) {
		if forClient == "" || accessForLocked(cfg, serverName, svc.Name).Allows(forClient) {
			serverPeer.Services = append(serverPeer.Services, svc)
		}
	}

	top.Peers = append(top.Peers, serverPeer)

	names := make([]string, 0, len(cfg.Clients))

	for _, c := range cfg.Clients {
		names = append(names, c.Name)
	}

	sort.Strings(names)

	for _, name := range names {
		c := cfg.ClientByName(name)

		// The peer's composite identity key travels with the topology so
		// other clients can authenticate it in the end-to-end pairing
		// handshake. It is a public key, not a secret.
		peer := protocol.Peer{ID: name, LocalIP: c.LocalIP, Key: c.PublicKey}

		if name == forClient {
			peer.Online = true
		} else {
			_, peer.Online = s.state.live[name]
		}

		if peer.Online {
			for _, svc := range servicesFor(name, cfg, s.state.announced[name]) {
				if name == forClient || accessForLocked(cfg, name, svc.Name).Allows(forClient) {
					peer.Services = append(peer.Services, svc)
				}
			}
		}

		top.Peers = append(top.Peers, peer)
	}

	return top
}

// peerLocalIP returns the local IP a peer maps to (server or client), or "".
func (s *Server) peerLocalIP(name string) string {
	s.state.mu.RLock()

	defer s.state.mu.RUnlock()

	if name == s.state.cfg.Server.EffectiveName() {
		return s.state.cfg.Server.EffectiveLocalIP()
	}

	if c := s.state.cfg.ClientByName(name); c != nil {
		return c.LocalIP
	}

	return ""
}

// serviceListenAddressLocked returns the local address where the owning peer
// listens for the given port/protocol. The caller must hold state.mu.
func serviceListenAddressLocked(cfg *config.File, owner string, port int, proto string) string {
	for _, sc := range cfg.ServicesForOwner(owner) {
		for _, p := range sc.Ports {
			if p.Port == port && strings.EqualFold(p.Protocol, proto) {
				return sc.EffectiveListenAddress()
			}
		}
	}

	return "127.0.0.1"
}
