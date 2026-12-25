// Package protocol defines the versioned message framing used by the
// umbralink server and client over a WebTransport (HTTP/3 over QUIC/TLS)
// session.
//
// # Control plane
//
// Every session uses one client-opened bidirectional stream as the control
// channel. Messages are encoded as:
//
//	[1 byte type][4 byte big-endian payload length][payload bytes]
//
// with JSON payloads for structured messages. The control plane carries the
// hello handshake, authentication, topology updates, service announcements,
// service status and liveness probes.
//
// # Data plane
//
// Tunneled service traffic does NOT travel over the control stream.
//
//   - TCP: one fresh WebTransport stream per tunneled connection. The first
//     bytes are a data-plane header (see DataHeader) identifying the target
//     peer, port and protocol. Everything after is raw connection payload.
//   - UDP: QUIC datagrams carrying the same header followed by one datagram
//     payload each.
//
// All confidentiality and integrity is provided by the underlying
// TLS 1.3/QUIC transport; this package only provides structure.
package protocol

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
)

const (
	// AppProtocol is the negotiated WebTransport application protocol identifier.
	// Version 4 adds TLS channel binding to the client authentication signature
	// (preventing a malicious server from relaying a client's signature to a
	// different server). Version 3 introduced composite (Ed25519 + ML-DSA-65)
	// identities and end-to-end encrypted client-to-client traffic. It is
	// deliberately incompatible with older versions: there is no plaintext or
	// unbound-auth fallback.
	AppProtocol = "umbralink/4"
	// DefaultPort is the port used when a server entry does not specify one.
	DefaultPort = 8443
	// DefaultPath is the HTTP path that upgrades to WebTransport.
	DefaultPath = "/umbralink"
)

// Type identifies a framed control message.
type Type uint8

// Control message types.
const (
	// TypeHello is sent by the client when it opens the control stream.
	TypeHello Type = 1
	// TypeHelloAck is the server's acknowledgement. Carries a fresh nonce.
	TypeHelloAck Type = 2
	// TypeAuth is the client's signature-based authentication message.
	TypeAuth Type = 3
	// TypeAuthResult is the server's authentication outcome.
	TypeAuthResult Type = 4
	// TypeTopology is pushed by the server after authentication and whenever
	// the set of peers or services changes.
	TypeTopology Type = 5
	// TypeServiceAnnounce is sent by a client to expose its own services.
	TypeServiceAnnounce Type = 6
	// TypeServiceStatus reports reachability of a service, as checked by the
	// service owner (the server for its own services, a client for the
	// services it announces). The server relays client reports to all clients.
	TypeServiceStatus Type = 7
	// TypePing carries a random 8-byte sequence for latency probes.
	TypePing Type = 8
	// TypePong mirrors a ping's sequence number.
	TypePong Type = 9
	// TypeErr signals a protocol-level error. Payload is a human-readable string.
	TypeErr Type = 10
	// TypeServiceNotify is sent by a client to the server to request a
	// notification for one of the services it exposes.
	TypeServiceNotify Type = 11
	// TypeServiceNotifyResult acknowledges a TypeServiceNotify request to the
	// requesting client (success or a stable error code).
	TypeServiceNotifyResult Type = 12
	// TypeServiceNotification is pushed by the server to the clients that are
	// allowed to receive a service notification.
	TypeServiceNotification Type = 13
	// TypeServiceConfigStatus is pushed by the server to a client that
	// advertised the service-config-requests capability, telling it which of
	// its announced services are configured/allowed, pending, or conflicted.
	TypeServiceConfigStatus Type = 14
)

const (
	// HeaderSize is the fixed part of a frame: 1 byte type + 4 byte length.
	HeaderSize = 5
	// MaxPayload is the maximum accepted control payload size in bytes (4 MiB,
	// leaves room for embedded icons inside topologies).
	MaxPayload = 4 << 20
	// MaxAuthPayload bounds the pre-authentication Hello/Auth frames. The
	// largest legitimate Auth frame (composite public key + signature tokens)
	// is well under 16 KiB. A 4 MiB pre-auth frame would let an unauthenticated
	// peer force a multi-megabyte allocation per connection.
	MaxAuthPayload = 64 << 10
	// MaxNameLen is the maximum length of a peer name in data-plane headers.
	MaxNameLen = 64
)

var (
	// ErrPayloadTooBig is returned when a frame exceeds MaxPayload.
	ErrPayloadTooBig = errors.New("protocol: payload exceeds maximum size")
	// ErrUnknownType is returned when a frame has an unrecognised type.
	ErrUnknownType = errors.New("protocol: unknown message type")
)

// Envelope is a decoded frame.
type Envelope struct {
	Type Type
	Data []byte
}

// Hello is exchanged at the start of a session to identify peers. The
// server's HelloAck nonce is incorporated into the client's Auth signature.
type Hello struct {
	AppName string   `json:"app"`
	Version string   `json:"version"`
	Nonce   [16]byte `json:"nonce"`
	// Capabilities advertises optional features understood by the sender.
	// Older peers ignore the field; new peers use it to avoid sending newer
	// control message types to peers that would not understand them.
	Capabilities []string `json:"capabilities,omitempty"`
}

// CapabilityServiceNotification is advertised by clients and servers that
// support service notifications (TypeServiceNotify/Result/Notification).
const CapabilityServiceNotification = "service-notification"

// CapabilityServiceConfigRequests is advertised by clients that understand
// TypeServiceConfigStatus and by servers that record service configuration
// requests from announcements.
const CapabilityServiceConfigRequests = "service-config-requests"

// Auth is the client's authentication message.
//
// The client signs the payload
//
//	"umbralink/auth/v3\x00" + <2-byte len><clientName> + <2-byte len><created (unix seconds, decimal)> + <2-byte len><channelBinding> + nonce
//
// with its composite (Ed25519 + ML-DSA-65) private key, where nonce is the
// 16-byte nonce from the server's HelloAck and channelBinding is derived from
// the TLS connection's exporter (see security.AuthChannelBinding). The server
// verifies both signature halves against the configured composite public key
// and enforces the key's age limit. Binding the signature to the TLS channel
// prevents a malicious server from relaying a client's signature to another
// server the client is registered on.
type Auth struct {
	ClientName string `json:"name"`
	// PublicKey is the composite public key token
	// ("umbralink-key-v1:ed25519+ml-dsa-65:<base64>"). It must match the key
	// configured on the server.
	PublicKey string `json:"pub"`
	// CreatedAt is the unix timestamp (seconds) when the keypair was created.
	CreatedAt int64 `json:"created"`
	// Signature is the composite signature token over SignPayload(nonce, binding).
	Signature string `json:"sig"`
}

// SignPayload returns the exact byte string this Auth message signs. The name,
// decimal creation time and channel binding are length-prefixed (2-byte
// big-endian) rather than delimited, so distinct values can never be spliced
// into the same bytes.
func (a Auth) SignPayload(nonce, channelBinding []byte) []byte {
	created := strconv.FormatInt(a.CreatedAt, 10)

	// The length prefixes are 16-bit. Reject oversized fields rather than
	// silently truncating their length and creating an ambiguous transcript.
	if len(a.ClientName) > 0xffff || len(created) > 0xffff || len(channelBinding) > 0xffff {
		return nil
	}

	out := make([]byte, 0, len(authPayloadPrefix)+2+len(a.ClientName)+2+len(created)+2+len(channelBinding)+len(nonce))

	out = append(out, authPayloadPrefix...)
	out = appendLengthPrefixed(out, a.ClientName)
	out = appendLengthPrefixed(out, created)
	out = appendLengthPrefixed(out, string(channelBinding))
	out = append(out, nonce...)

	return out
}

// appendLengthPrefixed appends s preceded by its 2-byte big-endian length.
func appendLengthPrefixed(dst []byte, s string) []byte {
	var n [2]byte

	binary.BigEndian.PutUint16(n[:], uint16(len(s)))

	dst = append(dst, n[:]...)

	return append(dst, s...)
}

// authPayloadPrefix domain-separates the authentication signature from every
// other signature this application produces with the same identity key.
const authPayloadPrefix = "umbralink/auth/v3\x00"

// AuthResult is the server's answer to Auth.
type AuthResult struct {
	OK       bool   `json:"ok"`
	ClientIP string `json:"ip,omitempty"`
	Error    string `json:"error,omitempty"`
	// ServerName is the server's own peer name. It is sent over the
	// TLS-authenticated session and is the ONLY peer name a client may treat
	// as "the server" (and therefore the only one it may talk to in plaintext
	// instead of end-to-end). Without this, a client had to trust the
	// topology's per-peer IsServer flag, which the server itself controls.
	ServerName string `json:"server,omitempty"`
	// AwaitingApproval indicates that the key signature was valid but the
	// client is not (yet) registered: the server recorded a join request and
	// will accept the client once an admin approves it.
	AwaitingApproval bool `json:"awaiting-approval,omitempty"`
	// Fingerprint identifies the recorded join request (it matches the
	// key fingerprint the client can compute locally).
	Fingerprint string `json:"fingerprint,omitempty"`
}

// ServicePort is one exposed port of a service.
type ServicePort struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"` // "tcp" or "udp"
}

// Service describes a named, addressable service exposed by a peer.
type Service struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"` // base64 PNG
	// HTTP marks the service as an HTTP (web) service. The GUI and the web
	// UI then offer a browser button that opens it at
	// http://<peer local IP>:<first tcp port>/.
	HTTP  bool          `json:"http,omitempty"`
	Ports []ServicePort `json:"ports"`
}

// Peer is one reachable peer in a topology: the server itself or a client.
type Peer struct {
	ID       string `json:"id"`
	LocalIP  string `json:"ip"` // the local loopback IP this peer maps to
	IsServer bool   `json:"server,omitempty"`
	Online   bool   `json:"online"`
	// Key is the peer's composite identity public-key token. Clients use it
	// to authenticate the peer in the end-to-end pairing handshake. Empty for
	// the server (which has no client identity key).
	Key      string    `json:"key,omitempty"`
	Services []Service `json:"services,omitempty"`
}

// Topology is the complete view the server pushes to a client: every peer
// (server + all clients) with the services the client may reach.
type Topology struct {
	// Subnet is the server's configured loopback subnet (CIDR). Clients use
	// it to reject peer addresses outside the mesh range.
	Subnet string `json:"subnet,omitempty"`
	Peers  []Peer `json:"peers"`
}

// ServiceAnnounce carries the services a client wants to expose.
type ServiceAnnounce struct {
	Services []Service `json:"services"`
}

// ServiceNotificationRequest asks the server to notify clients that can
// reach one of the requesting client's services.
type ServiceNotificationRequest struct {
	// RequestID is an opaque client-chosen correlation id echoed in the
	// result message.
	RequestID string `json:"requestId"`
	// Service is the name of a service owned by the requesting client.
	Service string `json:"service"`
	// Message is the notification body.
	Message string `json:"message"`
	// OptionalClientRestriction limits recipients to these client names. Empty
	// or omitted means every connected client that has access to the service.
	OptionalClientRestriction []string `json:"optionalClientRestriction,omitempty"`
}

// ServiceNotificationResult acknowledges a ServiceNotificationRequest.
type ServiceNotificationResult struct {
	RequestID string `json:"requestId"`
	OK        bool   `json:"ok"`
	ErrorCode string `json:"errorCode,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Stable service-notification rejection codes (ServiceNotificationResult.ErrorCode).
const (
	NotificationErrInvalidRequest     = "invalid-request"
	NotificationErrInvalidMessage     = "invalid-message"
	NotificationErrInvalidService     = "invalid-service"
	NotificationErrServiceNotFound    = "service-not-found"
	NotificationErrInvalidRestriction = "invalid-restriction"
	NotificationErrTooLarge           = "notification-too-large"
	NotificationErrRateLimited        = "rate-limited"
)

// ServiceNotification is delivered by the server to each authorized recipient.
type ServiceNotification struct {
	// Owner is the authenticated client that owns Service.
	Owner string `json:"owner"`
	// Service is the service name (also the notification title).
	Service string `json:"service"`
	// Message is the sender-supplied notification body.
	Message string `json:"message"`
	// Icon is the service's base64 PNG icon (optional).
	Icon string `json:"icon,omitempty"`
	// Sound is the service's base64 WAV/OGG/MP3 notification sound (optional;
	// set by the server UI). Receiving clients may override it locally.
	Sound string `json:"sound,omitempty"`
	// NotificationURL is the server-configured click target for this service
	// (http/https or a custom app scheme, optional).
	NotificationURL string `json:"notificationUrl,omitempty"`
}

// Service configuration state values reported to the owning client.
const (
	ServiceConfigAllowed       = "allowed"
	ServiceConfigPending       = "pending"
	ServiceConfigConflict      = "conflict"
	ServiceConfigNotConfigured = "not-configured"
)

// ServiceConfigState reports the server-side state of one service a client
// announced.
type ServiceConfigState struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// ServiceConfigStatus is pushed by the server to a client for its own
// announced services (capability-gated with CapabilityServiceConfigRequests).
type ServiceConfigStatus struct {
	Services []ServiceConfigState `json:"services"`
}

// ServiceStatus reports the reachability of one service of one peer.
type ServiceStatus struct {
	Peer      string `json:"peer"`
	Service   string `json:"service"`
	Reachable bool   `json:"reachable"`
}

// Data-plane header constants.
const (
	// ProtoTCP marks a data-plane stream/datagram that carries a TCP connection.
	ProtoTCP byte = 0
	// ProtoUDP marks a data-plane stream/datagram that carries a UDP datagram.
	ProtoUDP byte = 1
	// ProtoPair marks a client-to-client pairing stream: the two clients run
	// an authenticated key-exchange handshake over it. Pairing is
	// stream-only, always uses port 0, and is never subject to service access
	// control (it carries no service traffic).
	ProtoPair byte = 2
)

// IsKnownProto reports whether proto is a data-plane protocol this version
// understands.
func IsKnownProto(proto byte) bool {
	return proto == ProtoTCP || proto == ProtoUDP || proto == ProtoPair
}

// DataHeader is the fixed header prefixed to every data-plane stream and
// datagram:
//
//	[1B proto][2B port BE][1B targetLen][target name][1B sourceLen][source name]
//
// Target is the peer the traffic is addressed to; Source is the peer the
// traffic came from (the server fills this in when relaying). Source may be
// empty for frames opened directly by the origin client.
type DataHeader struct {
	Proto  byte
	Port   int
	Target string
	Source string
}

// MaxDataHeaderSize is the largest possible encoded header size.
const MaxDataHeaderSize = 1 + 2 + 1 + MaxNameLen + 1 + MaxNameLen

// EncodeDataHeader writes the data-plane header to w.
func EncodeDataHeader(w io.Writer, proto byte, port int, target, source string) error {
	if !IsKnownProto(proto) {
		return fmt.Errorf("protocol: unknown data proto %d", proto)
	}

	if len(target) == 0 || len(target) > MaxNameLen {
		return fmt.Errorf("protocol: invalid target name (len=%d)", len(target))
	}

	if len(source) > MaxNameLen {
		return fmt.Errorf("protocol: invalid source name (len=%d)", len(source))
	}

	if proto == ProtoPair {
		// Pairing streams carry no service port.
		if port != 0 {
			return fmt.Errorf("protocol: pairing header must use port 0 (got %d)", port)
		}
	} else if port < 1 || port > 65535 {
		return fmt.Errorf("protocol: invalid port %d", port)
	}

	var hdr [4]byte
	hdr[0] = proto
	binary.BigEndian.PutUint16(hdr[1:3], uint16(port))
	hdr[3] = byte(len(target))

	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}

	if _, err := w.Write([]byte(target)); err != nil {
		return err
	}

	var slen [1]byte

	slen[0] = byte(len(source))

	if _, err := w.Write(slen[:]); err != nil {
		return err
	}

	if len(source) > 0 {
		_, err := w.Write([]byte(source))
		return err
	}

	return nil
}

// DecodeDataHeader reads a data-plane header from r.
func DecodeDataHeader(r io.Reader) (DataHeader, error) {
	var hdr [4]byte

	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return DataHeader{}, err
	}

	if !IsKnownProto(hdr[0]) {
		return DataHeader{}, fmt.Errorf("protocol: unknown data proto %d", hdr[0])
	}

	// Port 0 is only meaningful for a pairing header: for service traffic it
	// has no service, and EncodeDataHeader rejects it, so accepting it would
	// let a malformed or hostile header reach the local dial paths unchecked.
	port := int(binary.BigEndian.Uint16(hdr[1:3]))

	if hdr[0] == ProtoPair {
		if port != 0 {
			return DataHeader{}, fmt.Errorf("protocol: pairing header must use port 0 (got %d)", port)
		}
	} else if port < 1 {
		return DataHeader{}, fmt.Errorf("protocol: invalid port %d", port)
	}

	tLen := int(hdr[3])

	if tLen == 0 || tLen > MaxNameLen {
		return DataHeader{}, fmt.Errorf("protocol: invalid target length %d", tLen)
	}

	target := make([]byte, tLen)

	if _, err := io.ReadFull(r, target); err != nil {
		return DataHeader{}, err
	}

	var slen [1]byte

	if _, err := io.ReadFull(r, slen[:]); err != nil {
		return DataHeader{}, err
	}

	sLen := int(slen[0])

	if sLen > MaxNameLen {
		return DataHeader{}, fmt.Errorf("protocol: invalid source length %d", sLen)
	}

	source := ""

	if sLen > 0 {
		src := make([]byte, sLen)

		if _, err := io.ReadFull(r, src); err != nil {
			return DataHeader{}, err
		}

		source = string(src)
	}

	return DataHeader{
		Proto:  hdr[0],
		Port:   port,
		Target: string(target),
		Source: source,
	}, nil
}

// AAD returns the canonical byte encoding of the header fields. The end-to-end
// datagram layer authenticates it as additional data, so a relay cannot change
// the protocol, port, target or source without breaking decryption.
func (h DataHeader) AAD() []byte {
	out := make([]byte, 0, MaxDataHeaderSize)

	out = append(out, h.Proto)

	var port [2]byte

	binary.BigEndian.PutUint16(port[:], uint16(h.Port))
	out = append(out, port[:]...)

	out = append(out, byte(len(h.Target)))
	out = append(out, h.Target...)
	out = append(out, byte(len(h.Source)))
	out = append(out, h.Source...)

	return out
}

// EncodeJSON serialises v as a JSON control payload.
func EncodeJSON(v any) ([]byte, error) { return json.Marshal(v) }

// DecodeJSON decodes a JSON control payload into out.
func DecodeJSON(data []byte, out any) error { return json.Unmarshal(data, out) }

// Encode serialises t and data as a single framed message and writes it to w.
func Encode(w io.Writer, t Type, data []byte) error {
	if len(data) > MaxPayload {
		return ErrPayloadTooBig
	}

	hdr := make([]byte, HeaderSize)
	hdr[0] = byte(t)

	binary.BigEndian.PutUint32(hdr[1:HeaderSize], uint32(len(data)))

	if _, err := w.Write(hdr); err != nil {
		return err
	}

	if len(data) > 0 {
		if _, err := w.Write(data); err != nil {
			return err
		}
	}

	return nil
}

// Decode reads a single framed message from r, bounded by MaxPayload.
func Decode(r io.Reader) (Envelope, error) {
	return DecodeLimited(r, MaxPayload)
}

// DecodeLimited reads a single framed message from r, rejecting payloads
// larger than max before allocating the payload buffer. A max above MaxPayload
// is clamped to MaxPayload.
func DecodeLimited(r io.Reader, max int) (Envelope, error) {
	if max <= 0 || max > MaxPayload {
		max = MaxPayload
	}

	hdr := make([]byte, HeaderSize)

	if _, err := io.ReadFull(r, hdr); err != nil {
		return Envelope{}, err
	}

	t := Type(hdr[0])
	n := binary.BigEndian.Uint32(hdr[1:HeaderSize])

	if n > uint32(max) {
		return Envelope{}, ErrPayloadTooBig
	}

	if !t.valid() {
		return Envelope{}, fmt.Errorf("%w: %d", ErrUnknownType, int(t))
	}

	data := make([]byte, n)

	if n > 0 {
		if _, err := io.ReadFull(r, data); err != nil {
			return Envelope{}, err
		}
	}

	return Envelope{Type: t, Data: data}, nil
}

func (t Type) valid() bool {
	switch t {
	case TypeHello, TypeHelloAck, TypeAuth, TypeAuthResult, TypeTopology,
		TypeServiceAnnounce, TypeServiceStatus, TypePing, TypePong, TypeErr,
		TypeServiceNotify, TypeServiceNotifyResult, TypeServiceNotification,
		TypeServiceConfigStatus:
		return true
	default:
		return false
	}
}
