package security

import (
	"crypto/mldsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"testing"
	"time"
)

func TestGenerateSelfSignedCert(t *testing.T) {
	cert, leaf, err := GenerateSelfSignedCert("umbralink", []string{"localhost"}, []string{"127.0.0.1"}, time.Hour)

	if err != nil {
		t.Fatalf("GenerateSelfSignedCert: %v", err)
	}

	if len(cert.Certificate) != 1 {
		t.Fatalf("expected 1 cert chain element, got %d", len(cert.Certificate))
	}

	if leaf.Subject.CommonName != "umbralink" {
		t.Fatalf("unexpected CN %q", leaf.Subject.CommonName)
	}

	if len(leaf.DNSNames) == 0 || len(leaf.IPAddresses) == 0 {
		t.Fatalf("expected SANs to be populated: %+v", leaf)
	}

	if fp := CertFingerprint(leaf); fp == "" {
		t.Fatal("expected non-empty fingerprint")
	}
}

func TestFingerprintRoundTrip(t *testing.T) {
	_, leaf, err := GenerateSelfSignedCert("x", nil, nil, time.Hour)

	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	pin := CertFingerprint(leaf)
	got, err := DecodeFingerprint(pin)

	if err != nil {
		t.Fatalf("DecodeFingerprint: %v", err)
	}

	if len(got) != 32 {
		t.Fatalf("expected 32-byte hash, got %d", len(got))
	}
}

func TestDecodeFingerprintInvalid(t *testing.T) {
	if _, err := DecodeFingerprint("!!!not-base64!!!"); err == nil {
		t.Fatal("expected error for invalid fingerprint")
	}

	// Valid base64 that does not encode a 32-byte hash must be rejected.
	short, err := DecodeFingerprint("AAAA") // 3 zero bytes

	if err == nil || len(short) == 32 {
		t.Fatalf("DecodeFingerprint accepted a non-32-byte pin: %v %v", short, err)
	}

	long, err := DecodeFingerprint(base64.RawStdEncoding.EncodeToString(make([]byte, 33)))

	if err == nil {
		t.Fatalf("DecodeFingerprint accepted a 33-byte pin: %v", long)
	}

	// A proper 32-byte pin (both encodings) is accepted.
	ok := base64.RawStdEncoding.EncodeToString(make([]byte, 32))

	if got, err := DecodeFingerprint(ok); err != nil || len(got) != 32 {
		t.Fatalf("raw 32-byte pin: %v %v", got, err)
	}

	if got, err := DecodeFingerprint(base64.StdEncoding.EncodeToString(make([]byte, 32))); err != nil || len(got) != 32 {
		t.Fatalf("std 32-byte pin: %v %v", got, err)
	}
}

func TestGenerateSelfSignedCertUsesMLDSA(t *testing.T) {
	_, leaf, err := GenerateSelfSignedCert("umbralink", nil, nil, time.Hour)

	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	if leaf.PublicKeyAlgorithm != x509.MLDSA {
		t.Fatalf("self-signed cert uses %v, want ML-DSA", leaf.PublicKeyAlgorithm)
	}

	if _, ok := leaf.PublicKey.(*mldsa.PublicKey); !ok {
		t.Fatalf("self-signed cert key is %T, want *mldsa.PublicKey", leaf.PublicKey)
	}
}

func TestIdentityCertVerify(t *testing.T) {
	kp, err := GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	cert, err := GenerateIdentityCert(kp.PrivateKey, "alice", time.Hour)

	if err != nil {
		t.Fatalf("GenerateIdentityCert: %v", err)
	}

	leaf := cert.Leaf

	if leaf == nil {
		t.Fatal("identity certificate has no parsed Leaf")
	}

	// The certificate must verify against the exact identity key it was
	// generated from.
	if err := VerifyPeerCertificate(leaf, kp.PublicKey, "alice"); err != nil {
		t.Fatalf("VerifyPeerCertificate: %v", err)
	}

	// A different identity key must be rejected.
	other, err := GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	if err := VerifyPeerCertificate(leaf, other.PublicKey, "alice"); err == nil {
		t.Fatal("VerifyPeerCertificate accepted a mismatched identity key")
	}

	// A different name must be rejected.
	if err := VerifyPeerCertificate(leaf, kp.PublicKey, "mallory"); err == nil {
		t.Fatal("VerifyPeerCertificate accepted a mismatched name")
	}
}

func TestDefaultCurvePreferencesHybridFirst(t *testing.T) {
	if len(DefaultCurvePreferences) == 0 || !IsHybridCurve(DefaultCurvePreferences[0]) {
		t.Fatalf("the first preferred curve must be hybrid: %v", DefaultCurvePreferences)
	}

	if IsHybridCurve(tls.X25519) {
		t.Fatal("X25519 must not be reported as hybrid")
	}
}

func TestClientTLSConfigModes(t *testing.T) {
	// insecure
	cfg, err := ClientTLSOptionsToConfig(ClientTLSOptions{Insecure: true})

	if err != nil || !cfg.InsecureSkipVerify {
		t.Fatalf("insecure mode not applied: cfg=%v err=%v", cfg, err)
	}

	// pin mode disables normal verification and installs a verifier (the pin
	// must be a valid 32-byte hash)
	pin := base64.RawStdEncoding.EncodeToString(make([]byte, 32))

	cfg, err = ClientTLSOptionsToConfig(ClientTLSOptions{Pin: pin})

	if err != nil {
		t.Fatalf("valid 32-byte pin should not error: %v", err)
	}

	// a non-32-byte pin is a clear config error, not a mid-handshake failure
	if _, err := ClientTLSOptionsToConfig(ClientTLSOptions{Pin: "AAAA"}); err == nil {
		t.Fatal("ClientTLSOptionsToConfig accepted a non-32-byte pin")
	}

	if !cfg.InsecureSkipVerify || cfg.VerifyConnection == nil {
		t.Fatalf("pin mode should set InsecureSkipVerify and a verifier: %+v", cfg)
	}

	// server name override
	cfg, err = ClientTLSOptionsToConfig(ClientTLSOptions{ServerName: "example.org"})

	if err != nil || cfg.ServerName != "example.org" {
		t.Fatalf("server-name override not applied: %+v err=%v", cfg, err)
	}
	_ = tls.Config{}
}
