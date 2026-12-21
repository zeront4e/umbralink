package client

import (
	"net"
	"time"

	"github.com/quic-go/webtransport-go"
)

// wtPairConn adapts a WebTransport stream into a net.Conn for the E2E pairing
// TLS handshake. crypto/tls needs LocalAddr/RemoteAddr and deadlines, which a
// WebTransport stream does not provide directly.
type wtPairConn struct {
	str *webtransport.Stream
}

func newWTPairConn(str *webtransport.Stream) net.Conn { return &wtPairConn{str: str} }

func (c *wtPairConn) Read(p []byte) (int, error)  { return c.str.Read(p) }
func (c *wtPairConn) Write(p []byte) (int, error) { return c.str.Write(p) }

// Close tears the pairing stream down in both directions: the handshake is
// over, and a half-open stream would linger until the session ends.
func (c *wtPairConn) Close() error {
	c.str.CancelRead(0)

	return c.str.Close()
}

func (c *wtPairConn) LocalAddr() net.Addr                { return wtAddr{} }
func (c *wtPairConn) RemoteAddr() net.Addr               { return wtAddr{} }
func (c *wtPairConn) SetDeadline(t time.Time) error      { return c.str.SetDeadline(t) }
func (c *wtPairConn) SetReadDeadline(t time.Time) error  { return c.str.SetReadDeadline(t) }
func (c *wtPairConn) SetWriteDeadline(t time.Time) error { return c.str.SetWriteDeadline(t) }

// wtAddr is the placeholder address used for WebTransport streams.
type wtAddr struct{}

func (wtAddr) Network() string { return "webtransport" }
func (wtAddr) String() string  { return "webtransport" }

// wtDataStream adapts a WebTransport stream for the E2E record layer. Its
// CloseWrite is the transport's send FIN; Close is a hard close that also
// cancels the read direction (so a torn-down relay never leaks a half-open
// stream).
type wtDataStream struct {
	*webtransport.Stream
}

func newWTDataStream(str *webtransport.Stream) *wtDataStream {
	return &wtDataStream{Stream: str}
}

func (s *wtDataStream) CloseWrite() error { return s.Stream.Close() }

func (s *wtDataStream) Close() error {
	s.CancelRead(0)

	return s.Stream.Close()
}
