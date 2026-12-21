package e2e

import (
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"

	"golang.org/x/crypto/chacha20poly1305"
)

// Record types. The type byte lives inside the sealed plaintext, so the relay
// cannot tell a data record from the FIN record.
const (
	recordData byte = 0
	recordFIN  byte = 1
)

// ErrStreamClosed is returned when writing to a stream whose send side was
// already closed.
var ErrStreamClosed = errors.New("e2e: stream send side is closed")

// Prefix is the plaintext stream prologue: it selects the pair and the
// per-stream salt. It is authenticated indirectly, because every record's key
// and AAD depend on it.
type Prefix struct {
	Version byte
	ID      [PairIDSize]byte
	Salt    [StreamSaltSize]byte
}

// Bytes renders the prefix.
func (p Prefix) Bytes() []byte {
	out := make([]byte, 0, streamPrefixSize)

	out = append(out, p.Version)
	out = append(out, p.ID[:]...)
	out = append(out, p.Salt[:]...)

	return out
}

// ReadPrefix reads a stream prefix from r.
func ReadPrefix(r io.Reader) (Prefix, error) {
	var (
		p   Prefix
		buf [streamPrefixSize]byte
	)

	if _, err := io.ReadFull(r, buf[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return p, fmt.Errorf("%w: short stream prefix", ErrBadPrefix)
		}

		return p, err
	}

	if buf[0] != Version {
		return p, fmt.Errorf("%w: unsupported stream version %d", ErrBadPrefix, buf[0])
	}

	p.Version = buf[0]
	copy(p.ID[:], buf[1:1+PairIDSize])
	copy(p.Salt[:], buf[1+PairIDSize:])

	return p, nil
}

// OpenStream wraps a newly opened data stream as its opener: it writes the
// prefix and derives the opener-to-acceptor write key.
//
// headerAAD is the canonical encoding of the plaintext data-plane routing
// header (protocol.DataHeader.AAD()). It is bound into every record's AAD, so
// a relay that rewrites the header (port, target or source) of the relayed
// stream makes every record fail authentication. Both ends must pass the same
// header value.
func (p *Pair) OpenStream(raw io.ReadWriteCloser, headerAAD []byte) (*Stream, error) {
	var prefix Prefix

	prefix.Version = Version
	prefix.ID = p.id

	if _, err := rand.Read(prefix.Salt[:]); err != nil {
		return nil, err
	}

	prefixBytes := prefix.Bytes()

	if err := writeFull(raw, prefixBytes); err != nil {
		return nil, err
	}

	writeKey, err := p.streamKey(prefix.Salt[:], DirOpener)

	if err != nil {
		return nil, err
	}

	readKey, err := p.streamKey(prefix.Salt[:], DirAcceptor)

	if err != nil {
		return nil, err
	}

	return newStream(raw, prefix, prefixBytes, headerAAD, readKey, writeKey, true)
}

// AcceptStream wraps an incoming data stream as its acceptor, using a prefix
// already read by the caller (the caller needs the prefix to find the pair).
// headerAAD is the canonical encoding of the routing header as received (see
// OpenStream); a mismatch with the opener's header fails authentication.
func (p *Pair) AcceptStream(raw io.ReadWriteCloser, prefix Prefix, headerAAD []byte) (*Stream, error) {
	if prefix.Version != Version {
		return nil, fmt.Errorf("%w: unsupported stream version %d", ErrBadPrefix, prefix.Version)
	}

	if prefix.ID != p.id {
		return nil, fmt.Errorf("%w: pairing id mismatch", ErrBadPrefix)
	}

	if err := p.acceptStreamSalt(prefix.Salt); err != nil {
		return nil, err
	}

	writeKey, err := p.streamKey(prefix.Salt[:], DirAcceptor)

	if err != nil {
		return nil, err
	}

	readKey, err := p.streamKey(prefix.Salt[:], DirOpener)

	if err != nil {
		return nil, err
	}

	// The prefix is written exactly once, by the opener; the acceptor must
	// never repeat it, or the opener would read it as a record header.
	return newStream(raw, prefix, prefix.Bytes(), headerAAD, readKey, writeKey, true)
}

// acceptStreamSalt records an acceptor-side stream salt and rejects a
// replayed prefix. The cache is bounded FIFO, evicting the oldest salt once it
// is full.
func (p *Pair) acceptStreamSalt(salt [StreamSaltSize]byte) error {
	p.streamMu.Lock()
	defer p.streamMu.Unlock()

	if p.seenStreams == nil {
		p.seenStreams = make(map[[StreamSaltSize]byte]struct{})
	}

	if _, ok := p.seenStreams[salt]; ok {
		return fmt.Errorf("%w: duplicate stream salt", ErrReplay)
	}

	p.seenStreams[salt] = struct{}{}
	p.streamOrder = append(p.streamOrder, salt)

	if len(p.streamOrder) > maxTrackedStreamSalts {
		old := p.streamOrder[0]
		p.streamOrder = p.streamOrder[1:]
		delete(p.seenStreams, old)
	}

	return nil
}

// Stream is an authenticated, encrypted record layer over one data stream. It
// implements io.ReadWriteCloser plus CloseWrite, so the repository's blocking
// half-close relay keeps working unchanged.
type Stream struct {
	raw     io.ReadWriteCloser
	prefix  Prefix
	prefixB []byte

	// headerAAD is the authenticated routing header (protocol.DataHeader.AAD),
	// bound into every record's AAD so the relay cannot rewrite it.
	headerAAD []byte

	rAEAD cipher.AEAD
	wAEAD cipher.AEAD

	// AAD for every record: the prefix, the routing header, and the record's
	// ciphertext length. (Length is deterministic from the plaintext length,
	// so it can be authenticated before sealing.)

	rCounter uint64
	wCounter uint64

	rmu sync.Mutex
	wmu sync.Mutex

	// Read state.
	buf    []byte
	readOK bool
	eof    bool
	rerr   error

	// Write state.
	wrotePrefix bool
	finSent     bool

	// closed guards the hard close.
	closed bool
}

func newStream(raw io.ReadWriteCloser, prefix Prefix, prefixBytes, headerAAD, readKey, writeKey []byte, prefixWritten bool) (*Stream, error) {
	rAEAD, err := chacha20poly1305.New(readKey)

	if err != nil {
		return nil, err
	}

	wAEAD, err := chacha20poly1305.New(writeKey)

	if err != nil {
		return nil, err
	}

	return &Stream{
		raw:         raw,
		prefix:      prefix,
		prefixB:     prefixBytes,
		headerAAD:   append([]byte(nil), headerAAD...),
		rAEAD:       rAEAD,
		wAEAD:       wAEAD,
		wrotePrefix: prefixWritten,
	}, nil
}

// Prefix returns the stream prefix.
func (s *Stream) Prefix() Prefix { return s.prefix }

// Read returns decrypted plaintext. It returns io.EOF only after a valid,
// authenticated FIN record; a bare transport EOF is reported as ErrTruncated.
func (s *Stream) Read(p []byte) (int, error) {
	s.rmu.Lock()

	defer s.rmu.Unlock()

	for len(s.buf) == 0 {
		if s.eof {
			return 0, io.EOF
		}

		if s.rerr != nil {
			return 0, s.rerr
		}

		if err := s.readRecord(); err != nil {
			s.rerr = err

			return 0, err
		}
	}

	n := copy(p, s.buf)

	s.buf = s.buf[n:]

	return n, nil
}

// readRecord reads and authenticates one record. The caller holds s.rmu.
func (s *Stream) readRecord() error {
	var lenBuf [4]byte

	if _, err := io.ReadFull(s.raw, lenBuf[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return ErrTruncated
		}

		return err
	}

	n := binary.BigEndian.Uint32(lenBuf[:])

	if n < 1+chacha20poly1305.Overhead || n > MaxCiphertextRecord {
		return fmt.Errorf("e2e: invalid record length %d", n)
	}

	ct := make([]byte, n)

	if _, err := io.ReadFull(s.raw, ct); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return ErrTruncated
		}

		return err
	}

	nonce := recordNonce(s.rCounter)
	aad := s.recordAAD(n)

	pt, err := s.rAEAD.Open(nil, nonce, ct, aad)

	if err != nil {
		return fmt.Errorf("e2e: record authentication failed: %w", err)
	}

	s.rCounter++

	if len(pt) == 0 {
		return errors.New("e2e: empty record")
	}

	switch pt[0] {
	case recordData:
		s.buf = pt[1:]
		return nil
	case recordFIN:
		if len(pt) != 1 {
			return errors.New("e2e: FIN record carries data")
		}

		s.eof = true

		return nil
	default:
		return fmt.Errorf("e2e: unknown record type %d", pt[0])
	}
}

// Write seals and writes p as one or more records.
func (s *Stream) Write(p []byte) (int, error) {
	s.wmu.Lock()

	defer s.wmu.Unlock()

	if s.finSent || s.closed {
		return 0, ErrStreamClosed
	}

	if err := s.ensurePrefixLocked(); err != nil {
		return 0, err
	}

	written := 0

	for len(p) > 0 {
		n := len(p)

		if n > MaxPlaintextRecord {
			n = MaxPlaintextRecord
		}

		if err := s.writeRecordLocked(recordData, p[:n]); err != nil {
			return written, err
		}

		written += n
		p = p[n:]
	}

	return written, nil
}

// ensurePrefixLocked writes the prefix if it has not been written yet. A
// stream with no data must still carry the prefix so its FIN can be read.
func (s *Stream) ensurePrefixLocked() error {
	if s.wrotePrefix {
		return nil
	}

	if err := writeFull(s.raw, s.prefixB); err != nil {
		return err
	}

	s.wrotePrefix = true

	return nil
}

// writeRecordLocked seals and writes one record. The caller holds s.wmu.
func (s *Stream) writeRecordLocked(t byte, payload []byte) error {
	pt := make([]byte, 0, 1+len(payload))

	pt = append(pt, t)
	pt = append(pt, payload...)

	ctLen := 1 + len(payload) + chacha20poly1305.Overhead

	var lenBuf [4]byte

	binary.BigEndian.PutUint32(lenBuf[:], uint32(ctLen))

	nonce := recordNonce(s.wCounter)

	ct := s.wAEAD.Seal(make([]byte, 0, ctLen), nonce, pt, s.recordAAD(uint32(ctLen)))

	s.wCounter++

	if err := writeFull(s.raw, lenBuf[:]); err != nil {
		return err
	}

	return writeFull(s.raw, ct)
}

// recordAAD returns prefix || routingHeader || 4-byte big-endian ciphertext
// length. Binding the routing header here means a relay cannot change the
// port, target or source of a relayed stream undetected.
func (s *Stream) recordAAD(ctLen uint32) []byte {
	aad := make([]byte, 0, len(s.prefixB)+len(s.headerAAD)+4)

	aad = append(aad, s.prefixB...)
	aad = append(aad, s.headerAAD...)

	var lenBuf [4]byte

	binary.BigEndian.PutUint32(lenBuf[:], ctLen)

	return append(aad, lenBuf[:]...)
}

// recordNonce builds the deterministic 96-bit record nonce: four zero bytes
// followed by the 64-bit big-endian counter. A reordered, duplicated or
// dropped record is therefore a decryption failure.
func recordNonce(counter uint64) []byte {
	nonce := make([]byte, chacha20poly1305.NonceSize)

	binary.BigEndian.PutUint64(nonce[4:], counter)

	return nonce
}

// CloseWrite seals an authenticated FIN record and then closes the send side of
// the underlying stream. The receiving peer reports io.EOF only after this
// record, which is what makes relay truncation detectable.
func (s *Stream) CloseWrite() error {
	s.wmu.Lock()

	defer s.wmu.Unlock()

	if s.finSent {
		return nil
	}

	if s.closed {
		return ErrStreamClosed
	}

	if err := s.ensurePrefixLocked(); err != nil {
		return err
	}

	if err := s.writeRecordLocked(recordFIN, nil); err != nil {
		return err
	}

	s.finSent = true

	if cw, ok := s.raw.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}

	return s.raw.Close()
}

// Close tears the stream down. It never fabricates a clean FIN: an aborted
// stream stays truncated for the peer.
func (s *Stream) Close() error {
	s.wmu.Lock()
	s.closed = true
	s.wmu.Unlock()

	return s.raw.Close()
}

// writeFull writes all of b.
func writeFull(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)

		if err != nil {
			return err
		}

		if n == 0 {
			return io.ErrShortWrite
		}

		b = b[n:]
	}

	return nil
}
