// Package probe checks whether a peer's locally exposed service ports are
// reachable. It is used by the service owner (the server for its own
// configured services, a client for the services it announces) to generate
// protocol.ServiceStatus reports.
package probe

import (
	"fmt"
	"net"
	"strings"
	"time"
)

// Port is one port of a service to probe.
type Port struct {
	Port     int
	Protocol string // "tcp" or "udp"
}

// PortTimeout bounds each individual port check.
const PortTimeout = 1 * time.Second

// CheckService probes the local ports of one service and reports whether the
// service is reachable. A service is reachable when every checkable (TCP)
// port accepts a connection. UDP ports cannot be verified without
// application cooperation and are ignored; if no port can be checked at all,
// both return values are false ("unknown") and callers should not report a
// status for the service. reachable is only ever true when verification
// actually succeeded.
func CheckService(listenAddr string, ports []Port) (reachable, checkable bool) {
	checkable = false

	for _, p := range ports {
		if !strings.EqualFold(p.Protocol, "tcp") {
			continue
		}

		checkable = true

		conn, err := net.DialTimeout("tcp", net.JoinHostPort(listenAddr, fmt.Sprint(p.Port)), PortTimeout)

		if err != nil {
			return false, true
		}

		_ = conn.Close()
	}

	return checkable, checkable
}
