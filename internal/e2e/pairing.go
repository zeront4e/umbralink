package e2e

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/zeront4e/umbralink/internal/security"
)

// Pairing handshake parameters.
const (
	// PairingALPN is the ALPN protocol of the pairing TLS session.
	PairingALPN = "umbralink-e2e/2"

	// PairingTimeout bounds one pairing handshake, including the identity
	// frame exchange.
	PairingTimeout = 15 * time.Second

	// identityCertValidity is how long the ephemeral identity certificate is
	// valid. It is generated per handshake, never stored.
	identityCertValidity = time.Hour

	// maxIdentityFrame caps the peer identity frame.
	maxIdentityFrame = 64 << 10
)

// Exporter label and context. Both peers must compute exactly the same
// exporter. It binds the entire TLS handshake transcript (including both
// certificates and the hybrid key exchange).
const (
	exporterLabel   = "umbralink-e2e-v2"
	exporterCtxBase = "umbralink/e2e/handshake/v2\x00"
	peerAuthPrefix  = "umbralink/e2e/peer-auth/v2\x00"
)

// Identity is the local endpoint's composite identity key.
type Identity struct {
	Name    string
	PrivKey []byte // 64-byte composite seed
	PubKey  []byte // 1984-byte composite public key
}

// identityFrame is the post-handshake identity exchange: each side proves
// possession of the full composite key (both Ed25519 and ML-DSA-65 halves) over
// the TLS exporter, and states which peer name it believes it is talking to.
type identityFrame struct {
	Name string `json:"name"`
	Key  string `json:"key"`
	Sig  string `json:"sig"`
}

// PairInitiator runs the initiating (TLS client) side of a pairing handshake
// with responderName, whose composite public key must be responderPub.
func PairInitiator(ctx context.Context, raw net.Conn, me *Identity, responderName string, responderPub []byte) (*Pair, error) {
	cert, err := security.GenerateIdentityCert(me.PrivKey, me.Name, identityCertValidity)

	if err != nil {
		return nil, err
	}

	cfg := &tls.Config{
		MinVersion:             tls.VersionTLS13,
		Certificates:           []tls.Certificate{cert},
		NextProtos:             []string{PairingALPN},
		ServerName:             responderName,
		SessionTicketsDisabled: true,
		// Pin the hybrid post-quantum key-exchange groups explicitly, like the
		// outer transport, so GODEBUG=tlsmlkem=0 or a future Go default change
		// cannot silently downgrade the E2E root secret's KEX.
		CurvePreferences: security.DefaultCurvePreferences,
		// Normal PKI is irrelevant here: the trust anchor is the peer's
		// identity key, checked below.
		InsecureSkipVerify: true, //nolint:gosec // custom identity-key verification
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) != 1 {
				return fmt.Errorf("e2e: expected exactly one peer certificate, got %d", len(cs.PeerCertificates))
			}

			return security.VerifyPeerCertificate(cs.PeerCertificates[0], responderPub, responderName)
		},
	}

	return runPairing(ctx, raw, me, cfg, false, me.Name, responderName, responderName, responderPub)
}

// PairResponder runs the responding (TLS server) side of a pairing handshake
// with initiatorName, whose composite public key must be initiatorPub.
func PairResponder(ctx context.Context, raw net.Conn, me *Identity, initiatorName string, initiatorPub []byte) (*Pair, error) {
	cert, err := security.GenerateIdentityCert(me.PrivKey, me.Name, identityCertValidity)

	if err != nil {
		return nil, err
	}

	cfg := &tls.Config{
		MinVersion:             tls.VersionTLS13,
		Certificates:           []tls.Certificate{cert},
		NextProtos:             []string{PairingALPN},
		ClientAuth:             tls.RequireAnyClientCert,
		SessionTicketsDisabled: true,
		// See PairInitiator: the E2E KEX must be hybrid post-quantum.
		CurvePreferences: security.DefaultCurvePreferences,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) != 1 {
				return fmt.Errorf("e2e: expected exactly one peer certificate, got %d", len(cs.PeerCertificates))
			}

			return security.VerifyPeerCertificate(cs.PeerCertificates[0], initiatorPub, initiatorName)
		},
	}

	return runPairing(ctx, raw, me, cfg, true, initiatorName, me.Name, initiatorName, initiatorPub)
}

// runPairing performs the handshake, the identity exchange, and the key
// derivation. initiatorName/responderName are role names, peerName is the name
// of the side whose frame we verify, and peerPub is that side's key.
func runPairing(ctx context.Context, raw net.Conn, me *Identity, cfg *tls.Config, serverSide bool, initiatorName, responderName, peerName string, peerPub []byte) (*Pair, error) {
	deadline := time.Now().Add(PairingTimeout)

	if err := raw.SetDeadline(deadline); err != nil {
		return nil, fmt.Errorf("e2e: set pairing deadline: %w", err)
	}

	hctx, cancel := context.WithTimeout(ctx, PairingTimeout)

	defer cancel()

	var conn *tls.Conn

	if serverSide {
		conn = tls.Server(raw, cfg)
	} else {
		conn = tls.Client(raw, cfg)
	}

	if err := conn.HandshakeContext(hctx); err != nil {
		return nil, fmt.Errorf("e2e: pairing handshake: %w", err)
	}

	state := conn.ConnectionState()

	// Fail closed unless the pairing handshake used the expected ALPN and a
	// hybrid post-quantum group (its exporter is the E2E root secret).
	if state.NegotiatedProtocol != PairingALPN {
		_ = conn.Close()

		return nil, fmt.Errorf("e2e: pairing negotiated unexpected ALPN %q", state.NegotiatedProtocol)
	}

	if !security.IsHybridCurve(state.CurveID) {
		_ = conn.Close()

		return nil, fmt.Errorf("e2e: pairing negotiated a non-hybrid key exchange group %s", state.CurveID)
	}

	if len(initiatorName) > 0xffff || len(responderName) > 0xffff || len(me.Name) > 0xffff {
		_ = conn.Close()

		return nil, errors.New("e2e: peer name is too long for the pairing transcript")
	}

	exporter, err := state.ExportKeyingMaterial(exporterLabel, exporterContext(initiatorName, responderName), 32)

	if err != nil {
		_ = conn.Close()

		return nil, fmt.Errorf("e2e: export pairing secret: %w", err)
	}

	role := RoleInitiator
	if serverSide {
		role = RoleResponder
	}

	pair, err := NewPair(exporter, role)

	if err != nil {
		_ = conn.Close()

		return nil, err
	}

	pair.curve = state.CurveID

	sigPayload := peerAuthPayload(exporter, pair.ID(), initiatorName, responderName)

	sig, err := security.Sign(me.PrivKey, sigPayload)

	if err != nil {
		_ = conn.Close()

		return nil, err
	}

	// The identity frame exchange is strictly ordered (initiator writes
	// first, responder answers) so it can never deadlock on a synchronous
	// transport with no write buffering.
	var peerFrame identityFrame

	if serverSide {
		peerFrame, err = readIdentityFrame(conn)

		if err == nil {
			err = writeIdentityFrame(conn, identityFrame{
				Name: me.Name,
				Key:  security.EncodePublicKey(me.PubKey),
				Sig:  sig,
			})
		}
	} else {
		err = writeIdentityFrame(conn, identityFrame{
			Name: me.Name,
			Key:  security.EncodePublicKey(me.PubKey),
			Sig:  sig,
		})

		if err == nil {
			peerFrame, err = readIdentityFrame(conn)
		}
	}

	if err != nil {
		_ = conn.Close()

		return nil, err
	}

	// The handshake is complete. Closing the pairing stream also releases the
	// relay's pairing slot. The derived keys stay valid.
	_ = conn.Close()

	if err := verifyIdentityFrame(peerFrame, peerName, peerPub, sigPayload); err != nil {
		return nil, err
	}

	return pair, nil
}

// appendName appends a length-prefixed name (2-byte big-endian length), so
// distinct names can never be spliced into the same byte string. runPairing
// validates that every name fits in 16 bits before building a transcript.
func appendName(dst []byte, name string) []byte {
	var n [2]byte

	binary.BigEndian.PutUint16(n[:], uint16(len(name)))

	dst = append(dst, n[:]...)

	return append(dst, name...)
}

// exporterContext binds the two role names into the exporter derivation.
func exporterContext(initiator, responder string) []byte {
	out := make([]byte, 0, len(exporterCtxBase)+len(initiator)+len(responder)+4)

	out = append(out, exporterCtxBase...)
	out = appendName(out, initiator)
	out = appendName(out, responder)

	return out
}

// peerAuthPayload is the exact byte string both sides sign after the
// handshake. It binds the exporter (and therefore the transcript), the pairing
// id, and both role names.
func peerAuthPayload(exporter []byte, id [PairIDSize]byte, initiator, responder string) []byte {
	out := make([]byte, 0, len(peerAuthPrefix)+len(exporter)+PairIDSize+len(initiator)+len(responder)+4)

	out = append(out, peerAuthPrefix...)
	out = append(out, exporter...)
	out = append(out, id[:]...)
	out = appendName(out, initiator)
	out = appendName(out, responder)

	return out
}

// verifyIdentityFrame checks the peer's post-handshake identity proof.
func verifyIdentityFrame(frame identityFrame, expectedName string, expectedPub []byte, sigPayload []byte) error {
	if frame.Name != expectedName {
		return fmt.Errorf("e2e: peer identified as %q, want %q", frame.Name, expectedName)
	}

	pub, err := security.ParsePublicKey(frame.Key)

	if err != nil {
		return fmt.Errorf("e2e: invalid peer identity key: %w", err)
	}

	if security.EncodePublicKey(pub) != security.EncodePublicKey(expectedPub) {
		return errors.New("e2e: peer identity key does not match the expected key")
	}

	if err := security.VerifySignature(pub, sigPayload, frame.Sig); err != nil {
		return fmt.Errorf("e2e: peer identity signature: %w", err)
	}

	return nil
}

// writeIdentityFrame writes a length-prefixed JSON identity frame.
func writeIdentityFrame(w io.Writer, f identityFrame) error {
	data, err := json.Marshal(f)

	if err != nil {
		return err
	}

	if len(data) > maxIdentityFrame {
		return errors.New("e2e: identity frame too large")
	}

	var hdr [4]byte

	binary.BigEndian.PutUint32(hdr[:], uint32(len(data)))

	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}

	_, err = w.Write(data)

	return err
}

// readIdentityFrame reads a length-prefixed JSON identity frame.
func readIdentityFrame(r io.Reader) (identityFrame, error) {
	var f identityFrame

	var hdr [4]byte

	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return f, fmt.Errorf("e2e: read identity frame header: %w", err)
	}

	n := binary.BigEndian.Uint32(hdr[:])

	if n == 0 || n > maxIdentityFrame {
		return f, fmt.Errorf("e2e: invalid identity frame length %d", n)
	}

	data := make([]byte, n)

	if _, err := io.ReadFull(r, data); err != nil {
		return f, fmt.Errorf("e2e: read identity frame: %w", err)
	}

	if err := json.Unmarshal(data, &f); err != nil {
		return f, fmt.Errorf("e2e: decode identity frame: %w", err)
	}

	return f, nil
}
