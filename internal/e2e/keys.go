// Package e2e implements the end-to-end encryption layer that protects
// client-to-client traffic from the relay server.
//
// A pair of clients first runs one mutually authenticated TLS 1.3 handshake
// over a relayed pairing stream (see pairing.go). That handshake uses hybrid
// post-quantum key exchange and ML-DSA-65 identity certificates, and both sides
// additionally exchange a composite Ed25519 + ML-DSA-65 signature over the
// TLS exporter, binding the full identity keys to the session. The exporter
// then yields a pairwise secret.
//
// Every data stream and every UDP datagram is sealed with ChaCha20-Poly1305
// under a key derived from that secret (stream.go, datagram in this file).
// The server never sees the secret, the handshake plaintext, or any payload:
// it only routes the plaintext data-plane header and the ciphertext.
//
// The package is transport-agnostic: it wraps any io.ReadWriteCloser (a
// WebTransport stream in the umbralink data path).
package e2e

import (
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"golang.org/x/crypto/chacha20poly1305"
)

// Protocol constants. These are private to the pair: the server sees them but
// cannot use them without the pair secret.
const (
	// Version is the E2E wire version carried in every prefix. Version 2 adds
	// per-direction monotonic sequence numbers (streams) and counters with
	// direction-separated keys (datagrams) so replay state never has to evict.
	Version byte = 2

	// PairIDSize is the number of bytes of the pairing identifier.
	PairIDSize = 16
	// StreamSaltSize is the per-stream random salt that derives the stream
	// keys, so two streams never share a key.
	StreamSaltSize = 16

	// streamSeqSize is the big-endian stream sequence number carried in the
	// prefix and authenticated as part of every record's AAD.
	streamSeqSize = 8

	// streamPrefixSize is version + pairing id + sequence + salt.
	streamPrefixSize = 1 + PairIDSize + streamSeqSize + StreamSaltSize

	// datagramNonceSize is the 96-bit ChaCha20-Poly1305 nonce. Its first four
	// bytes are zero. The last eight are the sender's monotonic counter.
	datagramNonceSize = 12

	// datagramPrefixSize is version + pairing id + nonce.
	datagramPrefixSize = 1 + PairIDSize + datagramNonceSize

	// MaxPlaintextRecord is the largest plaintext accepted in one stream
	// record.
	MaxPlaintextRecord = 32 << 10

	// MaxCiphertextRecord is the largest sealed record accepted: the type
	// byte plus MaxPlaintextRecord plus the AEAD tag.
	MaxCiphertextRecord = 1 + MaxPlaintextRecord + chacha20poly1305.Overhead
)

// Key-derivation labels. Changing any of them breaks compatibility between
// versions, which is why they carry the v1 suffix.
const (
	infoPairingID  = "umbralink/e2e/pairing-id/v1"
	infoPairSecret = "umbralink/e2e/pair-secret/v1"
	infoStreamKey  = "umbralink/e2e/stream/v1/"
	infoDatagram   = "umbralink/e2e/datagram/v1"

	// DirOpener and DirAcceptor are the two stream directions.
	DirOpener   = "opener-to-acceptor"
	DirAcceptor = "acceptor-to-opener"
)

var (
	// ErrTruncated is returned when a stream ends without a valid
	// authenticated FIN record: a relay that truncates the stream cannot make
	// it look like a clean end-of-stream.
	ErrTruncated = errors.New("e2e: stream ended without an authenticated FIN")

	// ErrNoPair reports that no pairing exists for the requested peer.
	ErrNoPair = errors.New("e2e: no pairing with peer")

	// ErrBadPrefix reports a malformed or mismatched stream/datagram prefix.
	ErrBadPrefix = errors.New("e2e: invalid prefix")

	// ErrReplay reports a replayed datagram or stream.
	ErrReplay = errors.New("e2e: replay detected")
)

// replayWindowSize is the number of sequence numbers tracked by the sliding
// anti-replay window (4096 bits = 512 bytes per direction).
const replayWindowSize = 4096

// Role identifies which side of the pairing handshake a Pair represents. It
// selects the datagram key direction and which peer's stream sequence space
// the receiver checks.
type Role uint8

const (
	// RoleInitiator is the TLS client of the pairing handshake.
	RoleInitiator Role = iota
	// RoleResponder is the TLS server of the pairing handshake.
	RoleResponder
)

func (r Role) valid() bool { return r == RoleInitiator || r == RoleResponder }

func (r Role) opposite() Role {
	if r == RoleInitiator {
		return RoleResponder
	}

	return RoleInitiator
}

func (r Role) directionLabel() string {
	if r == RoleInitiator {
		return "initiator-to-responder"
	}

	return "responder-to-initiator"
}

// replayWindow is a fixed-size sliding anti-replay window over 64-bit sequence
// numbers. It never evicts state in a way that would accept an old replay: a
// sequence older than the window is always rejected.
type replayWindow struct {
	mu    sync.Mutex
	seen  bool
	max   uint64
	words [replayWindowSize / 64]uint64 // bit i of word w = max - (w*64+i) seen
}

func (w *replayWindow) accept(seq uint64) bool {
	w.mu.Lock()

	defer w.mu.Unlock()

	if !w.seen {
		w.seen = true
		w.max = seq
		w.words = [replayWindowSize / 64]uint64{1}

		return true
	}

	if seq > w.max {
		shift := seq - w.max

		if shift >= replayWindowSize {
			w.words = [replayWindowSize / 64]uint64{}
		} else {
			w.shiftLocked(int(shift))
		}

		w.max = seq
		w.words[0] |= 1

		return true
	}

	diff := w.max - seq

	if diff >= replayWindowSize {
		return false
	}

	word := diff / 64
	mask := uint64(1) << (diff % 64)

	if w.words[word]&mask != 0 {
		return false
	}

	w.words[word] |= mask

	return true
}

// shiftLocked moves every seen bit toward older offsets (higher bit indices)
// after max advances by shift positions.
func (w *replayWindow) shiftLocked(shift int) {
	if shift <= 0 {
		return
	}

	wordShift := shift / 64
	bitShift := uint(shift % 64)

	var out [replayWindowSize / 64]uint64

	for i, v := range w.words {
		if v == 0 {
			continue
		}

		dst := i + wordShift

		if dst < len(out) {
			out[dst] |= v << bitShift
		}

		if bitShift > 0 && dst+1 < len(out) {
			out[dst+1] |= v >> (64 - bitShift)
		}
	}

	w.words = out
}

// Pair is the symmetric key material shared by two clients after a successful
// pairing handshake. It is safe for concurrent use.
type Pair struct {
	id     [PairIDSize]byte
	secret [32]byte
	role   Role

	dgramSend cipher.AEAD
	dgramRecv cipher.AEAD

	// curve is the TLS key-exchange group negotiated during pairing (hybrid
	// post-quantum. See security.IsHybridCurve). Recorded for assertion/tests.
	curve tls.CurveID

	// Monotonic send sequence spaces (streams opened / datagrams sent by this
	// side) and the matching receive windows for the remote side.
	streamSeq atomic.Uint64
	dgramSeq  atomic.Uint64

	streamRecvWin replayWindow
	dgramRecvWin  replayWindow
}

// NewPair derives the pair from a TLS exporter value. Both peers compute the
// same exporter for the same handshake. The labels are fixed and versioned.
// role selects the local side's direction-specific datagram keys and sequence
// spaces.
func NewPair(exporter []byte, role Role) (*Pair, error) {
	if !role.valid() {
		return nil, fmt.Errorf("e2e: invalid role %d", role)
	}

	if len(exporter) < 32 {
		return nil, fmt.Errorf("e2e: exporter too short (%d bytes)", len(exporter))
	}

	id, err := hkdf.Key(sha256.New, exporter, nil, infoPairingID, PairIDSize)

	if err != nil {
		return nil, fmt.Errorf("e2e: derive pairing id: %w", err)
	}

	secret, err := hkdf.Key(sha256.New, exporter, nil, infoPairSecret, 32)

	if err != nil {
		return nil, fmt.Errorf("e2e: derive pair secret: %w", err)
	}

	newDgramAEAD := func(sender Role) (cipher.AEAD, error) {
		key, err := hkdf.Key(sha256.New, secret, nil, infoDatagram+"/"+sender.directionLabel(), chacha20poly1305.KeySize)

		if err != nil {
			return nil, fmt.Errorf("e2e: derive datagram key: %w", err)
		}

		aead, err := chacha20poly1305.New(key)

		if err != nil {
			return nil, fmt.Errorf("e2e: datagram cipher: %w", err)
		}

		return aead, nil
	}

	dgramSend, err := newDgramAEAD(role)

	if err != nil {
		return nil, err
	}

	dgramRecv, err := newDgramAEAD(role.opposite())

	if err != nil {
		return nil, err
	}

	p := &Pair{
		role:      role,
		dgramSend: dgramSend,
		dgramRecv: dgramRecv,
	}

	copy(p.id[:], id)
	copy(p.secret[:], secret)

	return p, nil
}

// ID returns the pairing identifier carried in every stream and datagram.
func (p *Pair) ID() [PairIDSize]byte { return p.id }

// Curve returns the TLS key-exchange group negotiated for this pairing. Callers
// assert security.IsHybridCurve on it. The pairing fails closed otherwise.
func (p *Pair) Curve() tls.CurveID { return p.curve }

// streamKeys derives the read and write keys for one direction of one stream.
func (p *Pair) streamKey(salt []byte, dir string) ([]byte, error) {
	key, err := hkdf.Key(sha256.New, p.secret[:], salt, infoStreamKey+dir, chacha20poly1305.KeySize)

	if err != nil {
		return nil, fmt.Errorf("e2e: derive stream key: %w", err)
	}

	return key, nil
}

// datagramNonce builds the 96-bit datagram nonce for a monotonic counter. The
// two directions use distinct keys, so the same counter in each direction is
// safe.
func datagramNonce(seq uint64) []byte {
	nonce := make([]byte, datagramNonceSize)

	binary.BigEndian.PutUint64(nonce[4:], seq)

	return nonce
}

// SealDatagram encrypts one UDP payload for the peer. header is the canonical
// data-plane header bytes (protocol.DataHeader.AAD), authenticated as
// additional data so the relay cannot change the routing fields.
func (p *Pair) SealDatagram(header, payload []byte) ([]byte, error) {
	seq := p.dgramSeq.Add(1) - 1
	nonce := datagramNonce(seq)

	out := make([]byte, 0, datagramPrefixSize+len(payload)+chacha20poly1305.Overhead)
	out = append(out, Version)
	out = append(out, p.id[:]...)
	out = append(out, nonce...)
	out = p.dgramSend.Seal(out, nonce, payload, header)

	return out, nil
}

// DatagramPairID extracts the pairing identifier from a sealed datagram
// without decrypting it (it is not secret. It only selects the key).
func DatagramPairID(b []byte) ([PairIDSize]byte, error) {
	var id [PairIDSize]byte

	if len(b) < datagramPrefixSize+chacha20poly1305.Overhead {
		return id, fmt.Errorf("%w: datagram too short", ErrBadPrefix)
	}

	if b[0] != Version {
		return id, fmt.Errorf("%w: unsupported datagram version %d", ErrBadPrefix, b[0])
	}

	copy(id[:], b[1:1+PairIDSize])

	return id, nil
}

// OpenDatagram decrypts one UDP payload from the peer.
func (p *Pair) OpenDatagram(header, datagram []byte) ([]byte, error) {
	if len(datagram) < datagramPrefixSize+chacha20poly1305.Overhead {
		return nil, fmt.Errorf("%w: datagram too short", ErrBadPrefix)
	}

	if datagram[0] != Version {
		return nil, fmt.Errorf("%w: unsupported datagram version %d", ErrBadPrefix, datagram[0])
	}

	id := datagram[1 : 1+PairIDSize]

	if string(id) != string(p.id[:]) {
		return nil, fmt.Errorf("%w: pairing id mismatch", ErrBadPrefix)
	}

	nonce := datagram[1+PairIDSize : datagramPrefixSize]
	ciphertext := datagram[datagramPrefixSize:]

	// The first four nonce bytes are reserved zero. The last eight are the
	// sender's monotonic counter. Reject malformed reserved bytes.
	if nonce[0] != 0 || nonce[1] != 0 || nonce[2] != 0 || nonce[3] != 0 {
		return nil, fmt.Errorf("%w: malformed datagram nonce", ErrBadPrefix)
	}

	seq := binary.BigEndian.Uint64(nonce[4:])

	plain, err := p.dgramRecv.Open(nil, nonce, ciphertext, header)

	if err != nil {
		return nil, fmt.Errorf("e2e: datagram authentication failed: %w", err)
	}

	if !p.dgramRecvWin.accept(seq) {
		return nil, fmt.Errorf("%w: duplicate or stale datagram", ErrReplay)
	}

	return plain, nil
}
