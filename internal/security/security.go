// Package security provides the TLS helpers used by umbralink.
//
// umbralink runs over QUIC, which mandates TLS 1.3 for every connection. The
// server either loads a real certificate/key pair or, by default, generates an
// ephemeral self-signed ML-DSA-65 (post-quantum) certificate. The client
// verifies the server using one of three progressively more explicit
// strategies:
//
//  1. Standard X.509 verification against the system CA store (or a supplied
//     CA bundle) - the secure default for deployments with a trusted CA.
//  2. Certificate pinning - the client pins the SHA-256 hash of the server's
//     leaf certificate, which is ideal for self-signed / ephemeral servers and
//     resists a mis-issued or rogue CA. Because the pin is a hash, it also
//     authenticates the server against a future quantum attacker even when the
//     certificate itself is a classical (e.g. ACME) certificate.
//  3. Insecure (verification disabled) - intended for local development only.
//
// Key exchange is hybrid post-quantum (X25519MLKEM768 and friends). See
// DefaultCurvePreferences.
package security

import (
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"time"
)

// DefaultCertValidity is how long an ephemeral self-signed certificate is valid.
const DefaultCertValidity = 24 * time.Hour

// DefaultCurvePreferences is the TLS key-exchange group list used by both the
// server and the client. It puts the hybrid post-quantum groups first and
// keeps X25519 last as a fallback (an old peer that cannot do a hybrid group
// still connects, but every current peer negotiates a hybrid group).
//
// It is set explicitly rather than relying on the Go default so that a
// GODEBUG=tlsmlkem=0 (or a future default change) cannot silently disable the
// post-quantum key exchange.
var DefaultCurvePreferences = []tls.CurveID{
	tls.X25519MLKEM768,
	tls.SecP256r1MLKEM768,
	tls.SecP384r1MLKEM1024,
	tls.X25519,
}

// IsHybridCurve reports whether id is a hybrid post-quantum key-exchange group
// (one that combines a classical ECDH with ML-KEM).
func IsHybridCurve(id tls.CurveID) bool {
	switch id {
	case tls.X25519MLKEM768, tls.SecP256r1MLKEM768, tls.SecP384r1MLKEM1024:
		return true
	default:
		return false
	}
}

// GenerateSelfSignedCert creates an ephemeral self-signed ML-DSA-65 server
// certificate valid for the given duration, with the supplied DNS names and IP
// addresses as subjects/SANs. The returned certificate is safe to use directly
// in a tls.Config.
func GenerateSelfSignedCert(commonName string, dnsNames []string, ips []string, validFor time.Duration) (tls.Certificate, *x509.Certificate, error) {
	if commonName == "" {
		commonName = "umbralink"
	}

	if validFor <= 0 {
		validFor = DefaultCertValidity
	}

	key, err := mldsa.GenerateKey(mldsa.MLDSA65())

	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("generate ml-dsa-65 key: %w", err)
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))

	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("generate serial: %w", err)
	}

	now := time.Now()

	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(validFor),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dnsNames,
	}

	for _, ipStr := range ips {
		if ip := net.ParseIP(ipStr); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		}
	}

	if len(tmpl.DNSNames) == 0 && len(tmpl.IPAddresses) == 0 {
		tmpl.DNSNames = []string{"localhost"}
		tmpl.IPAddresses = []net.IP{net.IPv4(127, 0, 0, 1)}
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)

	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("create certificate: %w", err)
	}

	leaf, err := x509.ParseCertificate(der)

	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("parse certificate: %w", err)
	}

	cert := tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  key,
	}

	return cert, leaf, nil
}

// GenerateIdentityCert builds an ephemeral self-signed ML-DSA-65 certificate
// for the peer-to-peer pairing handshake, using the ML-DSA half of a composite
// identity key. It is not stored and is not a PKI credential: the peer checks
// that the certificate's public key is exactly the key it expects for the peer
// (and that the common name matches), so the normal CA chain is irrelevant.
func GenerateIdentityCert(privKey []byte, name string, validFor time.Duration) (tls.Certificate, error) {
	if name == "" {
		return tls.Certificate{}, errors.New("identity certificate: name is required")
	}

	if validFor <= 0 {
		validFor = time.Hour
	}

	key, err := MLDSAPrivateKey(privKey)

	if err != nil {
		return tls.Certificate{}, err
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))

	if err != nil {
		return tls.Certificate{}, fmt.Errorf("generate serial: %w", err)
	}

	now := time.Now()

	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(validFor),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{name},
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)

	if err != nil {
		return tls.Certificate{}, fmt.Errorf("create identity certificate: %w", err)
	}

	leaf, err := x509.ParseCertificate(der)

	if err != nil {
		return tls.Certificate{}, fmt.Errorf("parse identity certificate: %w", err)
	}

	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  key,
		Leaf:        leaf,
	}, nil
}

// LoadServerCert loads a PEM certificate and key pair for the server.
func LoadServerCert(certFile, keyFile string) ([]tls.Certificate, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)

	if err != nil {
		return nil, fmt.Errorf("load cert/key: %w", err)
	}

	return []tls.Certificate{cert}, nil
}

// CertFingerprint returns the base64 (RawStdEncoding) SHA-256 hash of the DER
// encoding of a certificate. This is the value used for certificate pinning.
func CertFingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)

	return base64.RawStdEncoding.EncodeToString(sum[:])
}

// VerifyPeerCertificate checks that cert is the self-signed identity
// certificate of the peer holding expectedPub: it must be self-signed, carry
// the expected ML-DSA-65 public key, and name expectedName. This replaces
// normal X.509 chain verification for the peer-to-peer pairing handshake,
// where the only trust anchor is the peer's known identity key (and,
// optionally, a pinned fingerprint).
func VerifyPeerCertificate(cert *x509.Certificate, expectedPub []byte, expectedName string) error {
	if cert == nil {
		return errors.New("peer did not present a certificate")
	}

	if expectedName == "" {
		return errors.New("expected peer name is required")
	}

	if cert.Subject.CommonName != expectedName {
		return fmt.Errorf("peer certificate names %q, want %q", cert.Subject.CommonName, expectedName)
	}

	named := false

	for _, n := range cert.DNSNames {
		if n == expectedName {
			named = true

			break
		}
	}

	if !named {
		return fmt.Errorf("peer certificate does not contain the expected DNS name %q", expectedName)
	}

	// Verify the self-signature directly: the identity certificate is a
	// leaf credential, not a CA, so CheckSignatureFrom (which enforces CA
	// constraints) would reject it by design.
	if err := cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature); err != nil {
		return fmt.Errorf("peer certificate is not self-signed: %w", err)
	}

	want, err := MLDSAPublicKey(expectedPub)

	if err != nil {
		return err
	}

	got, ok := cert.PublicKey.(*mldsa.PublicKey)

	if !ok {
		return fmt.Errorf("peer certificate uses %T, want an ML-DSA-65 key", cert.PublicKey)
	}

	if !got.Equal(want) {
		return errors.New("peer certificate public key does not match the expected identity key")
	}

	return nil
}

// AuthChannelBindingLabel is the TLS exporter label used to bind a client's
// authentication signature to the exact TLS connection carrying it. A
// signature over one server's TLS channel cannot be replayed by a malicious
// server against a different server the client is registered on.
const AuthChannelBindingLabel = "umbralink/auth-channel-binding/v1"

// AuthChannelBinding derives the per-connection authentication channel binding
// from the completed TLS 1.3 handshake state. Both the client and the server
// compute the same 32-byte value for one connection.
func AuthChannelBinding(state tls.ConnectionState) ([]byte, error) {
	if !state.HandshakeComplete {
		return nil, errors.New("auth channel binding: TLS handshake is not complete")
	}

	binding, err := state.ExportKeyingMaterial(AuthChannelBindingLabel, []byte("umbralink/auth/v3"), 32)

	if err != nil {
		return nil, fmt.Errorf("auth channel binding: %w", err)
	}

	if len(binding) != 32 {
		return nil, fmt.Errorf("auth channel binding: unexpected length %d", len(binding))
	}

	return binding, nil
}

// DecodeFingerprint decodes a base64 (RawStdEncoding) SHA-256 fingerprint,
// tolerating the standard StdEncoding form as well. A valid pin always decodes
// to exactly 32 bytes. Anything else is rejected here so a malformed pin is a
// clear local error instead of a mid-handshake mismatch.
func DecodeFingerprint(pin string) ([]byte, error) {
	if b, err := base64.RawStdEncoding.DecodeString(pin); err == nil {
		return checkFingerprintLen(b)
	}

	if b, err := base64.StdEncoding.DecodeString(pin); err == nil {
		return checkFingerprintLen(b)
	}

	return nil, errors.New("invalid certificate pin (expected base64 SHA-256)")
}

func checkFingerprintLen(b []byte) ([]byte, error) {
	if len(b) != sha256.Size {
		return nil, fmt.Errorf("invalid certificate pin: encodes %d bytes, want %d", len(b), sha256.Size)
	}

	return b, nil
}

// PinMismatchError reports that the server's leaf certificate did not match
// the configured SHA-256 pin. It is a permanent local/security failure: a
// reconnect cannot change the pin or the certificate identity.
type PinMismatchError struct {
	Got  string
	Want string
}

func (e *PinMismatchError) Error() string {
	return fmt.Sprintf("certificate pin mismatch: got %s, want %s", e.Got, e.Want)
}

// ClientTLSOptions configures how a client authenticates the server.
type ClientTLSOptions struct {
	// CAFile, when set, is a PEM file containing the CA (or CA bundle) to
	// verify the server certificate against, in place of the system roots.
	CAFile string
	// Pin, when set, is a base64 SHA-256 hash of the server leaf certificate
	// that must match exactly. When set, normal chain verification is bypassed
	// and only the pinned leaf is accepted.
	Pin string
	// ServerName, when set, overrides the TLS server name (SNI) used for
	// verification. Useful when dialing by IP.
	ServerName string
	// Insecure disables certificate verification entirely. Development only.
	Insecure bool
}

// ClientTLSConfig builds a *tls.Config for a umbralink client from the options.
func ClientTLSOptionsToConfig(opts ClientTLSOptions) (*tls.Config, error) {
	cfg := &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: DefaultCurvePreferences,
		ServerName:       opts.ServerName,
	}

	if opts.Insecure {
		cfg.InsecureSkipVerify = true //nolint:gosec // explicit dev-only opt-in
	}

	if opts.CAFile != "" {
		pem, err := os.ReadFile(opts.CAFile)

		if err != nil {
			return nil, fmt.Errorf("read CA file: %w", err)
		}

		pool := x509.NewCertPool()

		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("no valid certificates found in CA file %q", opts.CAFile)
		}

		cfg.RootCAs = pool
	}

	if pin := opts.Pin; pin != "" {
		want, err := DecodeFingerprint(pin)

		if err != nil {
			return nil, err
		}

		// Pinning bypasses normal verification: we accept the handshake, then
		// assert the exact leaf identity ourselves.
		cfg.InsecureSkipVerify = true

		cfg.VerifyConnection = func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 {
				return errors.New("server did not present a certificate")
			}

			sum := sha256.Sum256(state.PeerCertificates[0].Raw)

			// Constant-time: a plain byte loop would reveal through its
			// running time how many leading hash bytes match the pin.
			if subtle.ConstantTimeCompare(sum[:], want) != 1 {
				return &PinMismatchError{
					Got:  CertFingerprint(state.PeerCertificates[0]),
					Want: pin,
				}
			}

			return nil
		}
	}

	return cfg, nil
}
