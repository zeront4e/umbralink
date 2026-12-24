// Package httpapi implements the local HTTP action API shared by the
// umbralink server and GUI client. It is pure Go and deliberately knows
// nothing about Fyne or the transport internals: each host supplies a
// read-only status snapshot and the package owns settings, access tokens,
// access logging, the listener and the OpenAPI/Swagger documentation.
package httpapi

import "time"

// DefaultListenAddress and DefaultPort are the API defaults. The API is off
// until explicitly enabled.
const (
	DefaultListenAddress = "127.0.0.1"
	DefaultPort          = 8008
)

// InstanceKind identifies which umbralink role serves an API request.
type InstanceKind string

const (
	InstanceServer InstanceKind = "server"
	InstanceClient InstanceKind = "client"
)

// PeerKind distinguishes the relay server from client peers in a topology.
type PeerKind string

const (
	PeerServer PeerKind = "server"
	PeerClient PeerKind = "client"
)

// TransportProtocol is the protocol of one exposed service port.
type TransportProtocol string

const (
	ProtocolTCP TransportProtocol = "tcp"
	ProtocolUDP TransportProtocol = "udp"
)

// Reachability is the last known service reachability. Unknown is distinct
// from unreachable: no probe result has been received yet.
type Reachability string

const (
	ReachabilityUnknown     Reachability = "unknown"
	ReachabilityReachable   Reachability = "reachable"
	ReachabilityUnreachable Reachability = "unreachable"
)

// ConnectionState is the client's current session state.
type ConnectionState string

const (
	ConnectionConnected    ConnectionState = "connected"
	ConnectionConnecting   ConnectionState = "connecting"
	ConnectionReconnecting ConnectionState = "reconnecting"
	ConnectionDisconnected ConnectionState = "disconnected"
)

// InstanceInfo identifies the process answering get-status.
type InstanceInfo struct {
	Kind InstanceKind `json:"kind" doc:"Which umbralink role is serving this API."`
	Name string       `json:"name" doc:"Name of the server or client instance."`
}

// VersionInfo reports the umbralink version of the serving process.
type VersionInfo struct {
	Version string `json:"version" doc:"umbralink version of the process serving this API."`
}

// GetStatusResponse is the result of the get-status action. Exactly one of
// Client and Server is present, matching Instance.Kind.
type GetStatusResponse struct {
	Instance    InstanceInfo  `json:"instance"`
	Version     VersionInfo   `json:"version"`
	GeneratedAt time.Time     `json:"generatedAt" doc:"Time at which the snapshot was taken (RFC 3339, UTC)."`
	Client      *ClientStatus `json:"client,omitempty" doc:"Present when the API is served by a client."`
	Server      *ServerStatus `json:"server,omitempty" doc:"Present when the API is served by a server."`
}

// SendServiceNotificationRequest is the input of send-service-notification.
type SendServiceNotificationRequest struct {
	Service                   string   `json:"service" doc:"Name of a service that the client serving this API provides."`
	Message                   string   `json:"message" doc:"Notification message text."`
	OptionalClientRestriction []string `json:"optionalClientRestriction,omitempty" doc:"Optional client names that should receive the notification. Empty or omitted means every connected client with access to the service. Names still must have access to the service."`
}

// ClientStatus describes the GUI client's saved servers and the currently
// reachable peers. It is a point-in-time snapshot and does not include join
// paths, certificate pins or identity keys.
type ClientStatus struct {
	Connection ConnectionStatus `json:"connection"`
	Servers    []ServerSummary  `json:"servers" doc:"Servers saved in this client's server list."`
	Peers      []PeerSummary    `json:"peers" doc:"Peers currently present in the session topology, excluding this client itself."`
}

// ConnectionStatus describes the active client session.
type ConnectionStatus struct {
	State  ConnectionState `json:"state"`
	Server *ServerRef      `json:"server,omitempty" doc:"The server of the active or reconnecting session."`
}

// ServerRef identifies one server without exposing connection secrets.
type ServerRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ServerSummary is one saved server entry. Path and pin are intentionally
// absent.
type ServerSummary struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Connected bool   `json:"connected" doc:"True only for the server of the active session."`
}

// PeerSummary is one reachable server or client peer.
type PeerSummary struct {
	Name      string    `json:"name"`
	Kind      PeerKind  `json:"kind"`
	Connected bool      `json:"connected"`
	LocalIP   string    `json:"localIp,omitempty" doc:"Loopback address this client can dial to reach the peer; absent on server snapshots."`
	Services  []Service `json:"services" doc:"Services of the peer that are visible to this instance."`
}

// Service is the shared service representation used by several actions.
type Service struct {
	Name         string        `json:"name"`
	Description  string        `json:"description,omitempty"`
	HTTP         bool          `json:"http" doc:"Whether the service is an HTTP web service."`
	Ports        []ServicePort `json:"ports"`
	Reachability Reachability  `json:"reachability"`
}

// ServicePort is one exposed port of a service.
type ServicePort struct {
	Protocol TransportProtocol `json:"protocol"`
	Port     int               `json:"port"`
}

// ServerStatus describes the server's configured clients and its own
// services. The server API does not expose dialable local endpoints for
// remote client services; those live behind each client's own API.
type ServerStatus struct {
	Services []Service       `json:"services" doc:"Services owned by the server."`
	Clients  []ClientSummary `json:"clients" doc:"All configured clients, online or not."`
}

// ClientSummary is one configured server-side client.
type ClientSummary struct {
	Name      string    `json:"name"`
	LocalIP   string    `json:"localIp" doc:"Loopback IP assigned to this client in the mesh."`
	Connected bool      `json:"connected"`
	Services  []Service `json:"services" doc:"Services of the client when it is connected; empty otherwise."`
}
