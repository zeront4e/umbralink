package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/caddyserver/certmagic"
	pebbleca "github.com/letsencrypt/pebble/v2/ca"
	pebbledb "github.com/letsencrypt/pebble/v2/db"
	pebbleva "github.com/letsencrypt/pebble/v2/va"
	pebblewfe "github.com/letsencrypt/pebble/v2/wfe"
	"github.com/miekg/dns"
	"github.com/quic-go/quic-go"
	"github.com/zeront4e/umbralink/internal/config"
	"go.uber.org/zap"
)

// acmeTestDomain is the (fictional) domain the local Pebble CA issues a
// certificate for in TestACMEIssuanceEndToEnd. The test DNS server maps it to
// 127.0.0.1, so Pebble's VA HTTP-01 fetch lands on this host.
const acmeTestDomain = "acme.umbralink.test"

func freeTCPPort(t *testing.T) int {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}

	defer ln.Close()

	return ln.Addr().(*net.TCPAddr).Port
}

// startTestDNS runs a minimal TCP DNS server on 127.0.0.1 that answers A
// queries for domain with target and everything else with an empty NOERROR
// reply. Pebble's VA resolves ACME challenge hosts through it (its custom
// resolver is a plain DNS client, so a real listener is required).
func startTestDNS(t *testing.T, domain, target string) string {
	t.Helper()

	mux := dns.NewServeMux()

	mux.HandleFunc(".", func(w dns.ResponseWriter, r *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(r)

		if len(r.Question) > 0 && r.Question[0].Name == dns.Fqdn(domain) && r.Question[0].Qtype == dns.TypeA {
			rr, err := dns.NewRR(domain + ". 300 IN A " + target)

			if err != nil {
				t.Errorf("dns: building answer: %v", err)
				return
			}

			m.Answer = []dns.RR{rr}
		}

		if err := w.WriteMsg(m); err != nil {
			t.Errorf("dns: writing reply: %v", err)
		}
	})

	addr := "127.0.0.1:" + strconv.Itoa(freeTCPPort(t))

	srv := &dns.Server{Addr: addr, Net: "tcp", Handler: mux}

	go func() { _ = srv.ListenAndServe() }()

	t.Cleanup(func() { _ = srv.Shutdown() })

	return addr
}

// pebbleCA is a local ACME CA (Pebble: WFE + VA + CA) plus the certificate
// pools needed to trust its API endpoint and the certificates it issues.
type pebbleCA struct {
	dir           string
	apiRoots      *x509.CertPool // trusts the Pebble ACME API TLS endpoint
	caRoots       *x509.CertPool // trusts the CA root that signs issued certs
	intermediates *x509.CertPool // the CA's intermediate cert(s)
}

// newPebbleCA starts an in-process Pebble CA whose VA answers HTTP-01
// challenges on challengePort and resolves host names via dnsAddr.
func newPebbleCA(t *testing.T, challengePort int, dnsAddr string) *pebbleCA {
	t.Helper()

	// Skip the VA's random pre-validation sleeps so the test stays fast.
	t.Setenv("PEBBLE_VA_NOSLEEP", "1")

	logger := log.New(io.Discard, "pebble: ", 0)

	store := pebbledb.NewMemoryStore()

	profiles := map[string]pebbleca.Profile{
		"default": {
			Description:    "test",
			ValidityPeriod: 0, // CA default
		},
	}

	caImpl := pebbleca.New(logger, store, "", "ecdsa", 0, 1, profiles)
	vaImpl := pebbleva.New(logger, challengePort, 443, false, dnsAddr, store)
	wfeImpl := pebblewfe.New(logger, store, vaImpl, caImpl, nil, false, false, 0, 0)

	apiSrv := httptest.NewUnstartedServer(wfeImpl.Handler())
	apiSrv.StartTLS()

	t.Cleanup(apiSrv.Close)

	apiRoots := x509.NewCertPool()
	apiRoots.AddCert(apiSrv.Certificate())

	caRoots := x509.NewCertPool()
	caRoots.AddCert(caImpl.GetRootCert(0).Cert)

	intermediates := x509.NewCertPool()

	if ic := caImpl.GetIntermediateCert(0); ic != nil {
		intermediates.AddCert(ic.Cert)
	}

	return &pebbleCA{
		dir:           apiSrv.URL + pebblewfe.DirectoryPath,
		apiRoots:      apiRoots,
		caRoots:       caRoots,
		intermediates: intermediates,
	}
}

// usePebbleCA points the server's ACME issuer at the given local CA for the
// duration of the test. CA/TrustedRoots/HTTPProxy must be set on the
// template *before* NewACMEIssuer, because the ACME HTTP client is built
// from them during construction.
func usePebbleCA(t *testing.T, ca *pebbleCA) {
	t.Helper()

	origIssuer := newACMEIssuer

	newACMEIssuer = func(cfg *certmagic.Config) *certmagic.ACMEIssuer {
		cfg.Logger = zap.NewNop() // keep the test output quiet
		tpl := certmagic.DefaultACME
		tpl.Logger = zap.NewNop()
		tpl.CA = ca.dir
		tpl.TrustedRoots = ca.apiRoots
		tpl.HTTPProxy = func(*http.Request) (*url.URL, error) { return nil, nil } // no proxy
		return certmagic.NewACMEIssuer(cfg, tpl)
	}

	t.Cleanup(func() { newACMEIssuer = origIssuer })
}

// TestACMEIssuanceEndToEnd runs the full issuance path against a local ACME
// CA: certmagic answers the HTTP-01 challenge on the configured port, the
// issued leaf verifies against the CA root, the assets are persisted under
// <config dir>/certmagic, and the leaf is what the QUIC/HTTP3 endpoint
// actually serves (for both the domain SNI and any-SNI/IP dials).
func TestACMEIssuanceEndToEnd(t *testing.T) {
	challengePort := freeTCPPort(t)

	dnsAddr := startTestDNS(t, acmeTestDomain, "127.0.0.1")

	ca := newPebbleCA(t, challengePort, dnsAddr)

	usePebbleCA(t, ca)

	dir := t.TempDir()

	cfgPath := filepath.Join(dir, "configuration.yml")

	cfg := config.NewDefault()
	cfg.Server.Listen = "127.0.0.1:" + strconv.Itoa(freeUDPPort(t))
	cfg.Server.TLS.AcmeDomain = acmeTestDomain
	cfg.Server.TLS.AcmeEmail = "acme-test@umbralink.local" // non-empty: no interactive prompt
	cfg.Server.TLS.AcmeHTTPPort = challengePort

	if err := cfg.Save(cfgPath); err != nil {
		t.Fatalf("saving config: %v", err)
	}

	s, err := New(Options{
		Cfg:         cfg,
		ConfigPath:  cfgPath,
		WebUIListen: "off",
		Logger:      log.New(io.Discard, "", 0),
	})

	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	t.Cleanup(s.Close)

	ctx, cancel := context.WithCancel(context.Background())

	t.Cleanup(cancel)

	go func() { _ = s.Start(ctx) }()

	// Start does not return until the certificate is issued, so poll for it.
	deadline := time.Now().Add(90 * time.Second)

	for s.Leaf() == nil && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}

	leaf := s.Leaf()

	if leaf == nil {
		t.Fatal("server did not issue a certificate within deadline")
	}

	if s.ACMEDomain() != acmeTestDomain {
		t.Errorf("ACMEDomain() = %q, want %q", s.ACMEDomain(), acmeTestDomain)
	}

	// The leaf must cover the domain and verify against the local CA.
	found := false

	for _, name := range leaf.DNSNames {
		if name == acmeTestDomain {
			found = true
		}
	}

	if !found {
		t.Errorf("leaf does not cover %s (SANs: %v)", acmeTestDomain, leaf.DNSNames)
	}

	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:         ca.caRoots,
		Intermediates: ca.intermediates,
	}); err != nil {
		t.Errorf("leaf does not verify against the Pebble root: %v", err)
	}

	// The issued assets must be persisted for renewal.
	var files []string

	if err := filepath.WalkDir(filepath.Join(dir, "certmagic"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && d != nil && !d.IsDir() {
			files = append(files, path)
		}

		return nil
	}); err != nil {
		t.Errorf("walking certmagic storage: %v", err)
	}

	if len(files) == 0 {
		t.Errorf("no certificate assets persisted under %s", filepath.Join(dir, "certmagic"))
	}

	// The endpoint must actually serve the issued certificate over QUIC.
	// dialUntil retries because the listener is bound slightly after the leaf
	// is set.
	dialUntil := func(serverName string, skipVerify bool) *x509.Certificate {
		t.Helper()

		var lastErr error

		deadline := time.Now().Add(30 * time.Second)

		for time.Now().Before(deadline) {
			conn, err := quic.DialAddr(context.Background(), cfg.Server.Listen, &tls.Config{
				NextProtos:         []string{"h3"},
				ServerName:         serverName,
				RootCAs:            ca.caRoots,
				InsecureSkipVerify: skipVerify,
			}, &quic.Config{
				HandshakeIdleTimeout: 2 * time.Second,
				MaxIdleTimeout:       10 * time.Second,
			})

			if err == nil {
				t.Cleanup(func() { _ = conn.CloseWithError(0, "") })

				state := conn.ConnectionState().TLS

				if len(state.PeerCertificates) == 0 {
					t.Fatalf("QUIC handshake with %q: no peer certificate", serverName)
				}

				return state.PeerCertificates[0]
			}

			lastErr = err

			time.Sleep(200 * time.Millisecond)
		}

		t.Fatalf("QUIC handshake with %q never succeeded: %v", serverName, lastErr)

		return nil
	}

	if served := dialUntil(acmeTestDomain, false); !bytes.Equal(served.Raw, leaf.Raw) {
		t.Errorf("cert served for SNI %s does not match the issued leaf", acmeTestDomain)
	}

	// The old static cert served for any SNI; the same must hold now (e.g. a
	// client dialing by IP with a non-matching or empty SNI).
	if served := dialUntil("127.0.0.1", true); !bytes.Equal(served.Raw, leaf.Raw) {
		t.Error("cert served for an IP SNI does not match the issued leaf (any-SNI fallback broken)")
	}

	if served := dialUntil("", true); !bytes.Equal(served.Raw, leaf.Raw) {
		t.Error("cert served without SNI does not match the issued leaf (any-SNI fallback broken)")
	}

	// And the ACME endpoint itself must still be reachable: the challenge
	// listener only lives while a challenge is being answered, so the port is
	// free again after issuance.
	if _, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", challengePort), 500*time.Millisecond); err == nil {
		t.Error("ACME challenge port is still open after issuance; expected the temporary listener to be closed")
	}
}

// TestACMEIssuanceFailureRefusesToStart asserts the fail-loud contract: if
// the ACME server is unreachable, Start keeps retrying (no self-signed
// fallback) and returns the context error once it is cancelled, with the
// data plane never opened.
func TestACMEIssuanceFailureRefusesToStart(t *testing.T) {
	origIssuer := newACMEIssuer

	newACMEIssuer = func(cfg *certmagic.Config) *certmagic.ACMEIssuer {
		cfg.Logger = zap.NewNop() // keep the test output quiet
		tpl := certmagic.DefaultACME
		tpl.Logger = zap.NewNop()
		tpl.CA = "https://127.0.0.1:1/dir"                                        // nothing is listening on port 1
		tpl.HTTPProxy = func(*http.Request) (*url.URL, error) { return nil, nil } // no proxy
		return certmagic.NewACMEIssuer(cfg, tpl)
	}

	t.Cleanup(func() { newACMEIssuer = origIssuer })

	cfg := config.NewDefault()
	cfg.Server.Listen = "127.0.0.1:" + strconv.Itoa(freeUDPPort(t))
	cfg.Server.TLS.AcmeDomain = "fail.umbralink.test"
	cfg.Server.TLS.AcmeHTTPPort = freeTCPPort(t)

	s, err := New(Options{
		Cfg:         cfg,
		WebUIListen: "off",
		Logger:      log.New(io.Discard, "", 0),
	})

	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	t.Cleanup(s.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)

	t.Cleanup(cancel)

	errc := make(chan error, 1)

	go func() { errc <- s.Start(ctx) }()

	select {
	case err := <-errc:
		if err == nil {
			t.Fatal("Start returned nil although certificate issuance failed")
		}

		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Start returned %v; want the cancelled (deadline) context error", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Start did not return after the context deadline")
	}

	if s.Leaf() != nil {
		t.Error("a leaf certificate is set although issuance never succeeded")
	}
}
