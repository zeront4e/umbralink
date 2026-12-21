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
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"sync"

	"golang.org/x/crypto/chacha20poly1305"
)

// Protocol constants. These are private to the pair: the server sees them but
// cannot use them without the pair secret.
const (
	// Version is the E2E wire version carried in every prefix.
	Version byte = 1

	// PairIDSize is the number of bytes of the pairing identifier.
	PairIDSize = 16
	// StreamSaltSize is the per-stream random salt that derives the stream
	// keys, so two streams never share a key.
	StreamSaltSize = 16

	// streamPrefixSize is version + pairing id + salt.
	streamPrefixSize = 1 + PairIDSize + StreamSaltSize

	// datagramNonceSize is the per-datagram random nonce (96-bit, the
	// ChaCha20-Poly1305 nonce size).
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

	// ErrReplay reports a replayed datagram or a replayed stream salt.
	ErrReplay = errors.New("e2e: replay detected")

	// maxTrackedDatagramNonces bounds the per-pair replay cache of recently
	// seen datagram nonces.
	maxTrackedDatagramNonces = 65536

	// maxTrackedStreamSalts bounds the acceptor-side replay cache per pair.
	maxTrackedStreamSalts = 4096
)

// Pair is the symmetric key material shared by two clients after a successful
// pairing handshake. It is safe for concurrent use.
type Pair struct {
	id     [PairIDSize]byte
	secret [32]byte
	dgram  cipher.AEAD
	// curve is the TLS key-exchange group negotiated during pairing (hybrid
	// post-quantum; see security.IsHybridCurve). Recorded for assertion/tests.
	curve tls.CurveID

	// Datagram anti-replay state: the receiver remembers recently accepted
	// random nonces and rejects duplicates (bounded FIFO cache).
	dgramMu    sync.Mutex
	dgramSeen  map[[datagramNonceSize]byte]struct{}
	dgramOrder [][datagramNonceSize]byte

	// Acceptor-side stream replay cache: a stream salt may be used only once
	// per pairing. Bounded FIFO eviction keeps memory bounded.
	streamMu    sync.Mutex
	seenStreams map[[StreamSaltSize]byte]struct{}
	streamOrder [][StreamSaltSize]byte
}

// NewPair derives the pair from a TLS exporter value. Both peers compute the
// same exporter for the same handshake; the labels are fixed and versioned.
func NewPair(exporter []byte) (*Pair, error) {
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

	dgramKey, err := hkdf.Key(sha256.New, secret, nil, infoDatagram, chacha20poly1305.KeySize)

	if err != nil {
		return nil, fmt.Errorf("e2e: derive datagram key: %w", err)
	}

	dgram, err := chacha20poly1305.New(dgramKey)

	if err != nil {
		return nil, fmt.Errorf("e2e: datagram cipher: %w", err)
	}

	p := &Pair{
		dgram:       dgram,
		dgramSeen:   make(map[[datagramNonceSize]byte]struct{}),
		seenStreams: make(map[[StreamSaltSize]byte]struct{}),
	}

	copy(p.id[:], id)
	copy(p.secret[:], secret)

	return p, nil
}

// ID returns the pairing identifier carried in every stream and datagram.
func (p *Pair) ID() [PairIDSize]byte { return p.id }

// Curve returns the TLS key-exchange group negotiated for this pairing. Callers
// assert security.IsHybridCurve on it; the pairing fails closed otherwise.
func (p *Pair) Curve() tls.CurveID { return p.curve }

// streamKeys derives the read and write keys for one direction of one stream.
func (p *Pair) streamKey(salt []byte, dir string) ([]byte, error) {
	key, err := hkdf.Key(sha256.New, p.secret[:], salt, infoStreamKey+dir, chacha20poly1305.KeySize)

	if err != nil {
		return nil, fmt.Errorf("e2e: derive stream key: %w", err)
	}

	return key, nil
}

// SealDatagram encrypts one UDP payload for the peer. header is the canonical
// data-plane header bytes (protocol.DataHeader.AAD), authenticated as
// additional data so the relay cannot change the routing fields.
func (p *Pair) SealDatagram(header, payload []byte) ([]byte, error) {
	out := make([]byte, 0, datagramPrefixSize+len(payload)+chacha20poly1305.Overhead)

	nonce := make([]byte, datagramNonceSize)

	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}

	out = append(out, Version)
	out = append(out, p.id[:]...)
	out = append(out, nonce...)
	out = p.dgram.Seal(out, nonce, payload, header)

	return out, nil
}

// DatagramPairID extracts the pairing identifier from a sealed datagram
// without decrypting it (it is not secret; it only selects the key).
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

	plain, err := p.dgram.Open(nil, nonce, ciphertext, header)

	if err != nil {
		return nil, fmt.Errorf("e2e: datagram authentication failed: %w", err)
	}

	var nonceArr [datagramNonceSize]byte
	copy(nonceArr[:], nonce)

	if err := p.acceptDatagramNonce(nonceArr); err != nil {
		return nil, err
	}

	return plain, nil
}

// acceptDatagramNonce records a recently accepted datagram nonce and rejects
// duplicates. The cache is a bounded FIFO so memory stays flat.
func (p *Pair) acceptDatagramNonce(nonce [datagramNonceSize]byte) error {
	p.dgramMu.Lock()
	defer p.dgramMu.Unlock()

	if p.dgramSeen == nil {
		p.dgramSeen = make(map[[datagramNonceSize]byte]struct{})
	}

	if _, seen := p.dgramSeen[nonce]; seen {
		return fmt.Errorf("%w: duplicate datagram nonce", ErrReplay)
	}

	p.dgramSeen[nonce] = struct{}{}
	p.dgramOrder = append(p.dgramOrder, nonce)

	if len(p.dgramOrder) > maxTrackedDatagramNonces {
		old := p.dgramOrder[0]
		p.dgramOrder = p.dgramOrder[1:]
		delete(p.dgramSeen, old)
	}

	return nil
}
