package e2e

import (
	"bytes"
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/security"
)

// tcpPair returns both ends of a connected loopback TCP socket pair. A
// net.TCPConn is used (instead of net.Pipe) because the record layer relies on
// CloseWrite, i.e. a real half-close.
func tcpPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatal(err)
	}

	defer ln.Close()

	ch := make(chan net.Conn, 1)
	errCh := make(chan error, 1)

	go func() {
		c, err := ln.Accept()

		if err != nil {
			errCh <- err
			return
		}

		ch <- c
	}()

	a, err := net.Dial("tcp", ln.Addr().String())

	if err != nil {
		t.Fatal(err)
	}

	select {
	case b := <-ch:
		t.Cleanup(func() {
			_ = a.Close()
			_ = b.Close()
		})

		return a, b
	case err := <-errCh:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("accept timed out")
	}

	return nil, nil
}

// newTestIdentity generates a composite identity for tests.
func newTestIdentity(t *testing.T, name string) *Identity {
	t.Helper()

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	return &Identity{Name: name, PrivKey: kp.PrivateKey, PubKey: kp.PublicKey}
}

// TestPairingHandshake runs both sides of the pairing handshake and checks
// that they derive the same pair secret, the same identity, and can exchange
// datagrams.
func TestPairingHandshake(t *testing.T) {
	alice := newTestIdentity(t, "alice")
	bob := newTestIdentity(t, "bob")

	a, b := tcpPair(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	type result struct {
		pair *Pair
		err  error
	}

	aCh := make(chan result, 1)
	bCh := make(chan result, 1)

	go func() {
		p, err := PairInitiator(ctx, a, alice, "bob", bob.PubKey)
		aCh <- result{p, err}
	}()

	go func() {
		p, err := PairResponder(ctx, b, bob, "alice", alice.PubKey)
		bCh <- result{p, err}
	}()

	ra, rb := <-aCh, <-bCh

	if ra.err != nil {
		t.Fatalf("initiator: %v", ra.err)
	}

	if rb.err != nil {
		t.Fatalf("responder: %v", rb.err)
	}

	if ra.pair.ID() != rb.pair.ID() {
		t.Fatal("the two sides derived different pairing ids")
	}

	// The pairing KEX must be hybrid post-quantum (both sides enforce it).
	if !security.IsHybridCurve(ra.pair.Curve()) || !security.IsHybridCurve(rb.pair.Curve()) {
		t.Fatalf("pairing used a non-hybrid KEX group: %s / %s", ra.pair.Curve(), rb.pair.Curve())
	}

	header := []byte("hdr")

	sealed, err := ra.pair.SealDatagram(header, []byte("ping"))

	if err != nil {
		t.Fatal(err)
	}

	plain, err := rb.pair.OpenDatagram(header, sealed)

	if err != nil {
		t.Fatalf("open datagram: %v", err)
	}

	if string(plain) != "ping" {
		t.Fatalf("plaintext = %q", plain)
	}

	// The pairing id is not secret. Both sides must agree on it so the
	// responder can select the key for an incoming stream.
	id, err := DatagramPairID(sealed)

	if err != nil || id != rb.pair.ID() {
		t.Fatalf("DatagramPairID = %x, %v (want %x)", id, err, rb.pair.ID())
	}
}

// TestPairingRejectsWrongIdentityKey proves the handshake fails closed when the
// peer presents a certificate for a key other than the expected one (the
// malicious-relay key-substitution attack).
func TestPairingRejectsWrongIdentityKey(t *testing.T) {
	alice := newTestIdentity(t, "alice")
	bob := newTestIdentity(t, "bob")
	mallory := newTestIdentity(t, "bob")

	a, b := tcpPair(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	errCh := make(chan error, 1)

	go func() {
		_, err := PairInitiator(ctx, a, alice, "bob", mallory.PubKey)
		errCh <- err
	}()

	go func() {
		// The responder is the real bob: his certificate does not match the
		// key the initiator expects.
		_, _ = PairResponder(ctx, b, bob, "alice", alice.PubKey)
	}()

	if err := <-errCh; err == nil {
		t.Fatal("initiator accepted a certificate for an unexpected identity key")
	}
}

// TestPairingRejectsWrongName proves the peer name in the certificate is part
// of the identity check.
func TestPairingRejectsWrongName(t *testing.T) {
	alice := newTestIdentity(t, "alice")
	bob := newTestIdentity(t, "bob")

	a, b := tcpPair(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	errCh := make(chan error, 1)

	go func() {
		_, err := PairInitiator(ctx, a, alice, "carol", bob.PubKey)
		errCh <- err
	}()

	go func() {
		_, _ = PairResponder(ctx, b, bob, "alice", alice.PubKey)
	}()

	if err := <-errCh; err == nil {
		t.Fatal("initiator accepted a certificate with the wrong name")
	}
}

// testHeaderAAD stands in for a data-plane routing header in the stream tests.
var testHeaderAAD = []byte("test-routing-header")

// newTestPairs derives the two ends of a pairing from the same exporter, with
// opposite roles. Tests must use the matching side for each operation now that
// datagram keys are direction-separated and stream sequences are per-sender.
func newTestPairs(t *testing.T, seed byte) (*Pair, *Pair) {
	t.Helper()

	exporter := bytes.Repeat([]byte{seed}, 32)

	a, err := NewPair(exporter, RoleInitiator)
	if err != nil {
		t.Fatal(err)
	}

	b, err := NewPair(exporter, RoleResponder)
	if err != nil {
		t.Fatal(err)
	}

	return a, b
}

// TestStreamHeaderAADBound proves the routing header is authenticated: an
// acceptor that sees a different header cannot decrypt the stream (a relay
// cannot rewrite the port/source of a relayed TCP stream).
func TestStreamHeaderAADBound(t *testing.T) {
	pairA, pairB := newTestPairs(t, 5)

	a, b := tcpPair(t)

	sa, err := pairA.OpenStream(a, testHeaderAAD)

	if err != nil {
		t.Fatal(err)
	}

	writeErr := make(chan error, 1)

	go func() {
		_, err := sa.Write([]byte("hello"))
		writeErr <- err
	}()

	prefix, err := ReadPrefix(b)

	if err != nil {
		t.Fatal(err)
	}

	// The relay rewrote the header: the acceptor must use the tampered header.
	sb, err := pairB.AcceptStream(b, prefix, []byte("rewritten-header"))

	if err != nil {
		t.Fatal(err)
	}

	buf := make([]byte, 8)

	if _, err := sb.Read(buf); err == nil {
		t.Fatal("acceptor decrypted a stream with a mismatched routing header")
	}

	<-writeErr
}

// testPair returns a pair and two connected stream wrappers.
func testPair(t *testing.T) (*Pair, *Stream, *Stream) {
	t.Helper()

	pairA, pairB := newTestPairs(t, 7)

	a, b := tcpPair(t)

	sa, err := pairA.OpenStream(a, testHeaderAAD)

	if err != nil {
		t.Fatal(err)
	}

	prefix, err := ReadPrefix(b)

	if err != nil {
		t.Fatal(err)
	}

	sb, err := pairB.AcceptStream(b, prefix, testHeaderAAD)

	if err != nil {
		t.Fatal(err)
	}

	return pairA, sa, sb
}

func TestStreamRoundTrip(t *testing.T) {
	_, sa, sb := testPair(t)

	payload := bytes.Repeat([]byte("umbralink"), 10000) // > one record

	writeErr := make(chan error, 1)

	go func() {
		if _, err := sa.Write(payload); err != nil {
			writeErr <- err
			return
		}

		writeErr <- sa.CloseWrite()
	}()

	got, err := io.ReadAll(sb)

	if err != nil {
		t.Fatalf("read: %v", err)
	}

	if err := <-writeErr; err != nil {
		t.Fatalf("write: %v", err)
	}

	if !bytes.Equal(got, payload) {
		t.Fatalf("read %d bytes, want %d", len(got), len(payload))
	}
}

// TestStreamTruncationDetected proves that a relay which simply cuts the stream
// cannot fake a clean end-of-stream: the reader sees ErrTruncated, not EOF.
func TestStreamTruncationDetected(t *testing.T) {
	_, sa, sb := testPair(t)

	writeErr := make(chan error, 1)

	go func() {
		if _, err := sa.Write([]byte("partial")); err != nil {
			writeErr <- err
			return
		}

		// Hard close: no FIN record.
		writeErr <- sa.Close()
	}()

	buf := make([]byte, 16)

	if _, err := sb.Read(buf); err != nil {
		t.Fatalf("first read: %v", err)
	}

	_, err := sb.Read(buf)

	if err == nil {
		t.Fatal("expected an error after a truncated stream")
	}

	if err != io.EOF && err != ErrTruncated {
		t.Fatalf("read error = %v", err)
	}

	if err == io.EOF {
		t.Fatal("truncated stream reported a clean EOF")
	}

	<-writeErr
}

// TestStreamTamperDetected flips a ciphertext byte and expects an
// authentication failure.
func TestStreamTamperDetected(t *testing.T) {
	pairA, pairB := newTestPairs(t, 3)

	// Build the encrypted stream in memory by sealing records through a
	// buffer-backed writer.
	rw := newMemDuplex()
	sw, err := pairA.OpenStream(rw, testHeaderAAD)

	if err != nil {
		t.Fatal(err)
	}

	if _, err := sw.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}

	if err := sw.CloseWrite(); err != nil {
		t.Fatal(err)
	}

	raw := rw.buf.Bytes()

	// Flip a byte in the sealed region (after the prefix).
	raw[len(raw)-1] ^= 0xff

	sr, err := pairB.AcceptStream(newBytesReadWriteCloser(raw), Prefix{
		Version: Version,
		ID:      pairB.ID(),
		Seq:     sw.Prefix().Seq,
		Salt:    sw.Prefix().Salt,
	}, testHeaderAAD)

	if err != nil {
		t.Fatal(err)
	}

	if _, err := io.ReadAll(sr); err == nil {
		t.Fatal("tampered record was accepted")
	}
}

// TestDatagramRejectsTamperedHeader proves the routing header is authenticated
// as additional data.
func TestDatagramRejectsTamperedHeader(t *testing.T) {
	pairA, pairB := newTestPairs(t, 9)

	sealed, err := pairA.SealDatagram([]byte("header-a"), []byte("payload"))

	if err != nil {
		t.Fatal(err)
	}

	if _, err := pairB.OpenDatagram([]byte("header-b"), sealed); err == nil {
		t.Fatal("a datagram with a modified routing header was accepted")
	}
}

// TestDatagramRejectsReplayByOtherPair proves a datagram sealed by one pair
// cannot be opened by another (the server cannot replay a peer's datagram into
// a different pair).
func TestDatagramRejectsReplayByOtherPair(t *testing.T) {
	p1, _ := newTestPairs(t, 1)
	_, p2 := newTestPairs(t, 2)

	sealed, err := p1.SealDatagram(nil, []byte("payload"))

	if err != nil {
		t.Fatal(err)
	}

	if _, err := p2.OpenDatagram(nil, sealed); err == nil {
		t.Fatal("a datagram from another pairing was accepted")
	}
}

// memDuplex is an in-memory io.ReadWriteCloser that records everything written.
type memDuplex struct {
	buf bytes.Buffer
}

func newMemDuplex() *memDuplex { return &memDuplex{} }

func (m *memDuplex) Read(p []byte) (int, error)  { return 0, io.EOF }
func (m *memDuplex) Write(p []byte) (int, error) { return m.buf.Write(p) }
func (m *memDuplex) Close() error                { return nil }

// bytesReadWriteCloser serves a fixed byte slice and discards writes.
type bytesReadWriteCloser struct {
	r *bytes.Reader
}

func newBytesReadWriteCloser(b []byte) *bytesReadWriteCloser {
	return &bytesReadWriteCloser{r: bytes.NewReader(b)}
}

func (b *bytesReadWriteCloser) Read(p []byte) (int, error)  { return b.r.Read(p) }
func (b *bytesReadWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (b *bytesReadWriteCloser) Close() error                { return nil }
