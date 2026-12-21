package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/caddyserver/certmagic"
)

// newACMEIssuer builds the base ACME issuer for a certmagic config. It is a
// variable so tests can substitute the issuer (e.g. pointing it at a local
// ACME server such as Pebble instead of Let's Encrypt).
var newACMEIssuer = func(cfg *certmagic.Config) *certmagic.ACMEIssuer {
	return certmagic.NewACMEIssuer(cfg, certmagic.DefaultACME)
}

// acmeManager manages a single Let's Encrypt (ACME, HTTP-01) certificate for
// the server in-process: it owns the certmagic cache (which runs the
// background renewal loop) and the config used to issue and renew it, and
// exposes the tls.Config that serves the active (possibly renewed)
// certificate.
type acmeManager struct {
	domain string
	cfg    *certmagic.Config
	cache  *certmagic.Cache

	stopOnce sync.Once // cache.Stop is not idempotent
}

// newACMEManager builds a certmagic config and cache for managing one ACME
// HTTP-01 domain: assets are stored under storagePath and the challenge is
// answered on httpPort. It returns the manager and a tls.Config whose
// GetCertificate resolves the active certificate on every handshake, so an
// in-place renewal takes effect without a restart.
//
// The cache's required GetConfigForCert callback must return a config
// associated with the same cache; the chicken-and-egg is solved by a closure
// over the (initially nil) *Config pointer that is assigned once the config
// exists. The background maintenance loop only acts on certificates already
// in the cache, and the cache is empty until ManageSync runs, so the pointer
// is set well before it is ever dereferenced.
func newACMEManager(domain, email, storagePath string, httpPort int) (*acmeManager, *tls.Config) {
	m := &acmeManager{domain: domain}

	m.cache = certmagic.NewCache(certmagic.CacheOptions{
		GetConfigForCert: func(certmagic.Certificate) (*certmagic.Config, error) {
			return m.cfg, nil
		},
	})

	m.cfg = certmagic.New(m.cache, certmagic.Config{
		Storage: &certmagic.FileStorage{Path: storagePath},
		// Without these, a TLS handshake with an SNI that does not match the
		// domain (e.g. dialing by IP, or no SNI) would fail; the old static
		// cert served the same certificate for any SNI.
		DefaultServerName:  domain,
		FallbackServerName: domain,
	})

	iss := newACMEIssuer(m.cfg)

	iss.Email = email

	// Answer the HTTP-01 challenge on httpPort; there is no long-lived
	// 443/tcp listener to satisfy TLS-ALPN-01.
	iss.AltHTTPPort = httpPort

	iss.DisableTLSALPNChallenge = true

	m.cfg.Issuers = []certmagic.Issuer{iss}

	return m, m.cfg.TLSConfig()
}

// ensureIssued blocks, retrying, until the certificate for the domain is
// issued (or already present in storage) and cached. It returns nil on the
// first success, and a wrapped error if ctx is cancelled first. This lets the
// server refuse to start (no self-signed fallback) while still surviving slow
// DNS propagation or transient ACME outages.
func (m *acmeManager) ensureIssued(ctx context.Context, lg *log.Logger) error {
	const retryWait = 30 * time.Second

	for {
		if err := m.cfg.ManageSync(ctx, []string{m.domain}); err == nil {
			return nil
		} else if ctx.Err() != nil {
			return fmt.Errorf("acme: issuing certificate for %s: %w", m.domain, ctx.Err())
		} else {
			lg.Printf("acme: certificate issuance for %s failed: %v (retrying in %s)", m.domain, err, retryWait)
			select {
			case <-ctx.Done():
				return fmt.Errorf("acme: issuing certificate for %s: %w", m.domain, ctx.Err())
			case <-time.After(retryWait):
			}
		}
	}
}

// leaf returns the current leaf certificate for the domain (valid after
// ensureIssued).
func (m *acmeManager) leaf(ctx context.Context) (*x509.Certificate, error) {
	cert, err := m.cfg.CacheManagedCertificate(ctx, m.domain)

	if err != nil {
		return nil, err
	}

	if cert.Leaf != nil {
		return cert.Leaf, nil
	}

	chain := cert.Certificate.Certificate

	if len(chain) == 0 {
		return nil, errors.New("acme: certificate has no usable leaf")
	}

	return x509.ParseCertificate(chain[0])
}

// stop halts the background renewal loop. Safe to call multiple times and
// concurrently (both the Start error path and Close call it).
func (m *acmeManager) stop() {
	m.stopOnce.Do(func() { m.cache.Stop() })
}
