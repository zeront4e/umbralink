package client

import (
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/zeront4e/umbralink/internal/protocol"
)

// listenerMgr binds local listeners for every remote service the server told
// us we may reach (one listener per peer local-IP + port + protocol) and
// forwards traffic into the WebTransport session. It also handles traffic
// addressed to this client's own services.
type listenerMgr struct {
	c *Client

	mu sync.Mutex
	// desired listeners keyed by "ip:port/proto"
	tcp map[string]net.Listener
	udp map[string]*net.UDPConn
	// owning peer per listener key, so a topology that reassigns an address
	// to a different peer rebinds the listener instead of forwarding to the
	// stale peer.
	tcpOwner map[string]string
	udpOwner map[string]string
	// inbound local sockets for this client's own UDP services, keyed by
	// "source-peer/port" so each peer gets its own socket and responses are
	// never delivered to a different peer
	localUDP map[string]*localUDPSocket
	// bind errors for UI display, keyed by "ip:port/proto"
	bindErrs map[string]error
	// bindRetryPending marks the debounced re-apply scheduled after a failed
	// bind, so a port that frees up moments later is picked up without
	// waiting for the next topology broadcast. BindRetries counts the
	// consecutive failures per key (capped, see maxBindRetries).
	bindRetryPending bool
	bindRetries      map[string]int
	closed           bool
	// connSem admits at most maxTunneledConns concurrent local connections
	// being forwarded into the session.
	connSem chan struct{}
}

// maxLocalUDPSockets bounds the per-peer UDP sockets kept for this client's
// own services. The least recently used socket is closed when the cap is hit.
const maxLocalUDPSockets = 256

// maxTunneledConns bounds the local connections forwarded into the session at
// once. The server caps open data streams, so without this bound any local
// process could keep opening connections faster than streams can be granted
// and accumulate unbounded goroutines parked waiting to open one.
const maxTunneledConns = 256

// maxLocalListeners bounds how many local listener keys a topology may make
// the client bind, so a malicious server cannot exhaust file descriptors.
const maxLocalListeners = 2048

// isReservedClientLoopback reports whether ip is in the host-localhost ranges
// 127.0.0.0/24 and 127.0.1.0/24 that a client must never bind.
func isReservedClientLoopback(ip net.IP) bool {
	v4 := ip.To4()

	if v4 == nil || v4[0] != 127 {
		return false
	}

	return v4[1] == 0 && (v4[2] == 0 || v4[2] == 1)
}

// parseMeshSubnet validates the server-advertised mesh subnet instead of
// trusting it blindly: it must be a network address inside 127.0.0.0/8, at
// most /30, and must not overlap the host-localhost ranges.
func parseMeshSubnet(raw string) (*net.IPNet, bool) {
	if raw == "" {
		return nil, false
	}

	ip, n, err := net.ParseCIDR(raw)

	if err != nil {
		return nil, false
	}

	v4 := ip.To4()

	if v4 == nil || v4[0] != 127 || !v4.Equal(n.IP.To4()) {
		return nil, false
	}

	ones, bits := n.Mask.Size()

	if bits != 32 || ones > 30 {
		return nil, false
	}

	if isReservedClientLoopback(v4) {
		return nil, false
	}

	return n, true
}

// bindRetryDelay is how long a failed bind waits before the current topology
// is re-applied (a transient "port in use" from a just-closed process).
const bindRetryDelay = 2 * time.Second

// maxBindRetries is the number of consecutive bind retries per key before the
// client gives up on its own (a port held by another process will not free
// up on its own) - the next topology broadcast still re-applies it.
const maxBindRetries = 5

type localUDPSocket struct {
	uc       *net.UDPConn
	src      string // source peer this socket is dedicated to
	lastUsed time.Time
}

// localUDPKey identifies the socket for one local service port and source
// peer. The source peer is part of the key: a single shared socket would
// deliver a response to whichever peer wrote last.
func localUDPKey(srcPeer string, port int) string {
	return fmt.Sprintf("%s/%d", srcPeer, port)
}

func newListenerMgr(c *Client) *listenerMgr {
	return &listenerMgr{
		c:           c,
		tcp:         make(map[string]net.Listener),
		udp:         make(map[string]*net.UDPConn),
		tcpOwner:    make(map[string]string),
		udpOwner:    make(map[string]string),
		localUDP:    make(map[string]*localUDPSocket),
		bindErrs:    make(map[string]error),
		bindRetries: make(map[string]int),
		connSem:     make(chan struct{}, maxTunneledConns),
	}
}

// apply reconciles the local listeners with the given topology.
func (m *listenerMgr) apply(top protocol.Topology) {
	m.mu.Lock()

	defer m.mu.Unlock()

	if m.closed {
		return
	}

	self := m.c.Name()

	subnet, subnetOK := parseMeshSubnet(top.Subnet)

	if !subnetOK {
		m.c.log.Printf("ignoring topology: advertised subnet %q is not a valid mesh subnet", sanitizeClientLog(top.Subnet, 64))

		return
	}

	desired := make(map[string]string)
	ipOwners := make(map[string]string)
	seenPeers := 0

	for _, peer := range top.Peers {
		if peer.ID == self || !peer.Online {
			continue
		}

		seenPeers++

		if seenPeers > maxTopologyPeers {
			m.c.log.Printf("skipping remaining peers: topology exceeds %d peers", maxTopologyPeers)
			break
		}

		// Validate the peer's advertised loopback address before binding a
		// listener for its services: the topology comes from the server, and
		// binding an advertised address verbatim would let a rogue server
		// expose this client's mesh services on every interface (a
		// non-loopback IP, or an unparseable string that a UDP bind treats
		// as "any address").
		ip := net.ParseIP(peer.LocalIP)

		if ip == nil || ip.To4() == nil || ip.To4()[0] != 127 {
			m.c.log.Printf("skip %s: advertised address %q is not a loopback IPv4 address", sanitizeClientLog(peer.ID, 64), sanitizeClientLog(peer.LocalIP, 64))
			continue
		}

		// Never bind the host's own localhost range: a malicious server
		// must not be able to take over 127.0.0.1 ports or forward local
		// applications to a peer.
		if ip.To4().String() != peer.LocalIP {
			m.c.log.Printf("skip %s: advertised address %q is not a canonical IPv4 address", sanitizeClientLog(peer.ID, 64), sanitizeClientLog(peer.LocalIP, 64))
			continue
		}

		if v4 := ip.To4(); isReservedClientLoopback(v4) {
			m.c.log.Printf("skip %s: advertised address %q is in the localhost range", sanitizeClientLog(peer.ID, 64), sanitizeClientLog(peer.LocalIP, 64))
			continue
		}

		if !subnet.Contains(ip.To4()) {
			m.c.log.Printf("skip %s: advertised address %q is outside the mesh subnet %s", sanitizeClientLog(peer.ID, 64), sanitizeClientLog(peer.LocalIP, 64), sanitizeClientLog(top.Subnet, 64))
			continue
		}

		if owner, dup := ipOwners[peer.LocalIP]; dup && owner != peer.ID {
			m.c.log.Printf("skip %s: advertised address %q is already used by %s", sanitizeClientLog(peer.ID, 64), sanitizeClientLog(peer.LocalIP, 64), sanitizeClientLog(owner, 64))
			continue
		}

		ipOwners[peer.LocalIP] = peer.ID

		for _, svc := range peer.Services {
			if len(desired) >= maxLocalListeners {
				break
			}

			for _, p := range svc.Ports {
				if len(desired) >= maxLocalListeners {
					break
				}

				if p.Port < 1 || p.Port > 65535 {
					continue
				}

				proto := strings.ToLower(strings.TrimSpace(p.Protocol))

				if proto != "tcp" && proto != "udp" {
					continue
				}

				key := fmt.Sprintf("%s:%d/%s", peer.LocalIP, p.Port, proto)

				if prev, ok := desired[key]; ok && prev != peer.ID {
					continue
				}

				desired[key] = peer.ID

				switch proto {
				case "tcp":
					if l, ok := m.tcp[key]; ok {
						if m.tcpOwner[key] != peer.ID {
							_ = l.Close()
							delete(m.tcp, key)
							delete(m.tcpOwner, key)
							m.bindTCP(peer.ID, peer.LocalIP, p.Port, key)
						}
					} else {
						m.bindTCP(peer.ID, peer.LocalIP, p.Port, key)
					}
					m.tcpOwner[key] = peer.ID
				case "udp":
					if uc, ok := m.udp[key]; ok {
						if m.udpOwner[key] != peer.ID {
							_ = uc.Close()
							delete(m.udp, key)
							delete(m.udpOwner, key)
							m.bindUDP(peer.ID, peer.LocalIP, p.Port, key)
						}
					} else {
						m.bindUDP(peer.ID, peer.LocalIP, p.Port, key)
					}
					m.udpOwner[key] = peer.ID
				}
			}
		}
	}

	// Close listeners that are no longer needed (and drop their stale bind
	// errors / retry counters so the UI does not keep reporting a port that
	// is no longer part of the topology).
	for key, l := range m.tcp {
		if _, ok := desired[key]; !ok {
			_ = l.Close()
			delete(m.tcp, key)
			delete(m.tcpOwner, key)
			delete(m.bindErrs, key)
			delete(m.bindRetries, key)
		}
	}

	for key, uc := range m.udp {
		if _, ok := desired[key]; !ok {
			_ = uc.Close()
			delete(m.udp, key)
			delete(m.udpOwner, key)
			delete(m.bindErrs, key)
			delete(m.bindRetries, key)
		}
	}

	// A key whose bind never succeeded has no listener in the maps above but
	// may still carry a stale error / retry counter: drop it too.
	for key := range m.bindErrs {
		if _, ok := desired[key]; !ok {
			delete(m.bindErrs, key)
		}
	}

	for key := range m.bindRetries {
		if _, ok := desired[key]; !ok {
			delete(m.bindRetries, key)
		}
	}

	// Drop the local-service UDP sockets of peers that are no longer in the
	// topology (they are only needed while that peer can send datagrams).
	online := make(map[string]bool, len(top.Peers))

	for _, peer := range top.Peers {
		online[peer.ID] = true
	}

	for key, sock := range m.localUDP {
		if !online[sock.src] {
			_ = sock.uc.Close()
			delete(m.localUDP, key)
		}
	}
}

func (m *listenerMgr) bindTCP(peerID, ip string, port int, key string) {
	l, err := net.Listen("tcp", net.JoinHostPort(ip, fmt.Sprint(port)))

	if err != nil {
		m.bindErrs[key] = err
		m.c.log.Printf("bind %s failed: %v", key, err)
		m.noteBindFailureLocked(key)
		return
	}

	delete(m.bindErrs, key)
	delete(m.bindRetries, key)

	m.tcp[key] = l
	m.c.log.Printf("listening on %s -> %s:%d/tcp", key, peerID, port)

	go m.acceptLoop(l, peerID, port, key)
}

func (m *listenerMgr) bindUDP(peerID, ip string, port int, key string) {
	uc, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(ip), Port: port})

	if err != nil {
		m.bindErrs[key] = err
		m.c.log.Printf("bind %s failed: %v", key, err)
		m.noteBindFailureLocked(key)
		return
	}

	delete(m.bindErrs, key)
	delete(m.bindRetries, key)

	m.udp[key] = uc
	m.c.log.Printf("listening on %s -> %s:%d/udp", key, peerID, port)

	go m.udpReadLoop(uc, peerID, port, key)
}

// noteBindFailureLocked counts the consecutive bind failures for a key and
// schedules the debounced re-apply while the key is still within its retry
// budget. The caller holds m.mu.
func (m *listenerMgr) noteBindFailureLocked(key string) {
	m.bindRetries[key]++

	if m.bindRetries[key] > maxBindRetries {
		return
	}

	m.scheduleBindRetryLocked()
}

// scheduleBindRetryLocked schedules one re-apply of the current topology
// after a short delay, so a bind that failed because the port was still held
// by a dying process is retried without waiting for the next topology
// broadcast. The caller holds m.mu.
func (m *listenerMgr) scheduleBindRetryLocked() {
	if m.closed || m.bindRetryPending {
		return
	}

	m.bindRetryPending = true

	go func() {
		time.Sleep(bindRetryDelay)

		m.mu.Lock()

		m.bindRetryPending = false

		closed := m.closed

		m.mu.Unlock()

		if closed {
			return
		}

		m.c.listeners.apply(m.c.Topology())
	}()
}

func (m *listenerMgr) acceptLoop(l net.Listener, peerID string, port int, key string) {
	for {
		conn, err := l.Accept()

		if err != nil {
			return
		}

		go m.handleTCPConn(conn, peerID, port, key)
	}
}

// handleTCPConn forwards one accepted local connection to the peer's service.
func (m *listenerMgr) handleTCPConn(conn net.Conn, peerID string, port int, key string) {
	defer conn.Close()

	// Admit only a bounded number of concurrent tunnels: each one holds a
	// data stream (the server caps those), so without this a flood of local
	// connections parks unbounded goroutines waiting to open a stream.
	select {
	case m.connSem <- struct{}{}:
		defer func() { <-m.connSem }()
	default:
		m.c.log.Printf("too many concurrent tunnels to %s:%d. Closing local connection", peerID, port)
		return
	}

	str, err := m.c.openDataStream(protocol.ProtoTCP, port, peerID)

	if err != nil {
		m.c.log.Printf("open stream to %s:%d: %v", peerID, port, err)
		return
	}

	defer str.Close()

	// A local application is using a tunneled service. Count it as an open
	// tunnel (so the idle watchdog never closes a session that still carries
	// one) and record the activity.
	m.c.beginTunnel()

	defer m.c.endTunnel()

	relay(&activityRW{c: m.c, inner: str}, &activityRW{c: m.c, inner: conn})
}

func (m *listenerMgr) udpReadLoop(uc *net.UDPConn, peerID string, port int, key string) {
	buf := make([]byte, 65000)

	for {
		n, _, err := uc.ReadFromUDP(buf)

		if err != nil {
			return
		}

		// A local application sent a datagram into the tunnel: activity.
		m.c.TouchActivity()

		if err := m.c.sendDatagram(protocol.ProtoUDP, port, peerID, buf[:n]); err != nil {
			m.c.log.Printf("send datagram to %s:%d: %v", peerID, port, err)
		}
	}
}

// udpIncoming delivers a datagram to this client's own local UDP service at
// the given port. Every source peer gets its own upstream socket, so the
// service's response is routed back to the peer that sent the datagram and
// never to a different peer that happened to write last.
func (m *listenerMgr) udpIncoming(srcPeer string, port int, payload []byte) {
	if len(payload) == 0 || srcPeer == "" {
		return
	}

	// Only deliver to local ports this client actually exposes. Any other
	// port the server names is dropped (see Client.exposedService).
	if !m.c.exposedService(protocol.ProtoUDP, port) {
		m.c.log.Printf("udp from %s: dropping, port %d is not an exposed service", sanitizeClientLog(srcPeer, 64), port)
		return
	}

	key := localUDPKey(srcPeer, port)

	m.mu.Lock()

	sock, ok := m.localUDP[key]

	if !ok {
		if len(m.localUDP) >= maxLocalUDPSockets {
			m.evictLRULocked()
		}

		addr, err := net.ResolveUDPAddr("udp", net.JoinHostPort(m.c.localServiceAddr(), fmt.Sprint(port)))

		if err != nil {
			m.mu.Unlock()
			m.c.log.Printf("udp to local service %d: cannot resolve %q: %v", port, m.c.localServiceAddr(), err)
			return
		}

		uc, err := net.DialUDP("udp", nil, addr)

		if err != nil {
			m.mu.Unlock()
			m.c.log.Printf("udp to local service %d: not reachable: %v", port, err)
			return
		}

		sock = &localUDPSocket{uc: uc, src: srcPeer}

		m.localUDP[key] = sock

		go m.localUDPReadLoop(key, port, sock)
	}

	sock.lastUsed = time.Now()

	m.mu.Unlock()

	if _, err := sock.uc.Write(payload); err != nil {
		m.c.log.Printf("write to local udp service %d: %v", port, err)
	}
}

// evictLRULocked closes the least recently used local UDP socket. The caller
// must hold m.mu and the map must be at its cap.
func (m *listenerMgr) evictLRULocked() {
	var (
		oldestKey  string
		oldestTime time.Time
	)

	for key, sock := range m.localUDP {
		if oldestKey == "" || sock.lastUsed.Before(oldestTime) {
			oldestKey = key
			oldestTime = sock.lastUsed
		}
	}

	if oldestKey == "" {
		return
	}

	_ = m.localUDP[oldestKey].uc.Close()
	delete(m.localUDP, oldestKey)
}

// localUDPReadLoop forwards responses from a local UDP service back to the
// one peer this socket is dedicated to.
func (m *listenerMgr) localUDPReadLoop(key string, port int, sock *localUDPSocket) {
	buf := make([]byte, 65000)

	for {
		n, _, err := sock.uc.ReadFromUDP(buf)

		if err != nil {
			m.mu.Lock()

			if m.localUDP[key] == sock {
				delete(m.localUDP, key)
			}

			m.mu.Unlock()

			return
		}

		if err := m.c.sendDatagram(protocol.ProtoUDP, port, sock.src, buf[:n]); err != nil {
			m.c.log.Printf("send udp response to %s:%d: %v", sanitizeClientLog(sock.src, 64), port, err)
		}
	}
}

// teardown closes all listeners and local sockets.
func (m *listenerMgr) teardown() {
	m.mu.Lock()

	defer m.mu.Unlock()

	if m.closed {
		return
	}

	m.closed = true

	for _, l := range m.tcp {
		_ = l.Close()
	}

	for _, uc := range m.udp {
		_ = uc.Close()
	}

	for _, s := range m.localUDP {
		_ = s.uc.Close()
	}

	m.tcp = make(map[string]net.Listener)
	m.udp = make(map[string]*net.UDPConn)
	m.tcpOwner = make(map[string]string)
	m.udpOwner = make(map[string]string)
	m.localUDP = make(map[string]*localUDPSocket)
	m.bindRetries = make(map[string]int)
}

func (m *listenerMgr) bindErrors() map[string]error {
	m.mu.Lock()

	defer m.mu.Unlock()

	out := make(map[string]error, len(m.bindErrs))

	for k, v := range m.bindErrs {
		out[k] = v
	}

	return out
}
