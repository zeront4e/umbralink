package security

import (
	"bytes"
	"encoding/base64"
	"testing"
	"time"
)

func TestGenerateKeyPairSignVerify(t *testing.T) {
	kp, err := GenerateKeyPair()

	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}

	if len(kp.PrivateKey) != PrivKeySize || len(kp.PublicKey) != PubKeySize {
		t.Fatalf("unexpected key sizes: %d %d", len(kp.PrivateKey), len(kp.PublicKey))
	}

	msg := []byte("hello\x00world")
	sig, err := Sign(kp.PrivateKey, msg)

	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	if err := VerifySignature(kp.PublicKey, msg, sig); err != nil {
		t.Fatalf("VerifySignature: %v", err)
	}

	if err := VerifySignature(kp.PublicKey, append(msg, 'x'), sig); err == nil {
		t.Fatal("expected verification failure for tampered message")
	}

	// Tampering with either signature half must fail: both must verify.
	rawSig, err := ParseSignature(sig)

	if err != nil {
		t.Fatal(err)
	}

	rawSig[len(rawSig)-1] ^= 0xff

	if err := VerifySignature(kp.PublicKey, msg, sigTokenPrefix+AlgorithmEd25519MLDSA65+":"+base64.RawStdEncoding.EncodeToString(rawSig)); err == nil {
		t.Fatal("expected verification failure for tampered ml-dsa signature")
	}

	rawSig, _ = ParseSignature(sig)
	rawSig[0] ^= 0xff

	if err := VerifySignature(kp.PublicKey, msg, sigTokenPrefix+AlgorithmEd25519MLDSA65+":"+base64.RawStdEncoding.EncodeToString(rawSig)); err == nil {
		t.Fatal("expected verification failure for tampered ed25519 signature")
	}
}

func TestCompositeKeyHalves(t *testing.T) {
	kp, _ := GenerateKeyPair()

	edSeed, mlSeed, err := SplitPrivateKey(kp.PrivateKey)

	if err != nil || len(edSeed) != Ed25519SeedSize || len(mlSeed) != MLDSASeedSize {
		t.Fatalf("split private key: %v (%d/%d)", err, len(edSeed), len(mlSeed))
	}

	edPub, mlPub, err := SplitPublicKey(kp.PublicKey)

	if err != nil || len(edPub) != Ed25519PubSize || len(mlPub) != MLDSAPubSize {
		t.Fatalf("split public key: %v (%d/%d)", err, len(edPub), len(mlPub))
	}

	if _, err := MLDSAPrivateKey(kp.PrivateKey); err != nil {
		t.Fatalf("MLDSAPrivateKey: %v", err)
	}

	if _, err := MLDSAPublicKey(kp.PublicKey); err != nil {
		t.Fatalf("MLDSAPublicKey: %v", err)
	}
}

func TestPublicKeyEncodeDecode(t *testing.T) {
	kp, _ := GenerateKeyPair()
	enc := EncodePublicKey(kp.PublicKey)
	dec, err := ParsePublicKey(enc)

	if err != nil {
		t.Fatalf("ParsePublicKey: %v", err)
	}

	if !bytes.Equal(dec, kp.PublicKey) {
		t.Fatal("round trip mismatch")
	}

	if _, err := ParsePublicKey("not-base64!!"); err == nil {
		t.Fatal("expected error for invalid encoding")
	}

	if _, err := ParsePublicKey("AQID"); err == nil {
		t.Fatal("expected error for wrong length")
	}
}

func TestFingerprintStable(t *testing.T) {
	kp, _ := GenerateKeyPair()

	f1 := PublicKeyFingerprint(kp.PublicKey)
	f2 := PublicKeyFingerprint(kp.PublicKey)

	if f1 != f2 || f1 == "" {
		t.Fatalf("fingerprint not stable: %q %q", f1, f2)
	}
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	secret := []byte("0123456789abcdef")
	ek, err := EncryptPrivateKey(secret, "correct horse battery staple")

	if err != nil {
		t.Fatalf("EncryptPrivateKey: %v", err)
	}

	got, err := ek.Decrypt("correct horse battery staple")

	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}

	if !bytes.Equal(got, secret) {
		t.Fatal("round trip mismatch")
	}

	if _, err := ek.Decrypt("wrong password"); err == nil {
		t.Fatal("expected error for wrong password")
	}
}

func TestEncryptedKeyMarshal(t *testing.T) {
	secret := []byte("data")
	ek, _ := EncryptPrivateKey(secret, "pw")
	blob := ek.Marshal()

	var back EncryptedKey

	if err := back.Unmarshal(blob); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	got, err := back.Decrypt("pw")

	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}

	if !bytes.Equal(got, secret) {
		t.Fatal("round trip mismatch")
	}

	if err := back.Unmarshal([]byte("short")); err == nil {
		t.Fatal("expected error for short blob")
	}
}

// TestEncryptPrivateKeyUsesCurrentFormat covers the format-versioned blob:
// new keys are sealed with the strongest KDF parameters and the blob carries
// the version, so decryption later can pick the right parameters.
func TestEncryptPrivateKeyUsesCurrentFormat(t *testing.T) {
	secret := []byte("0123456789abcdef")

	ek, err := EncryptPrivateKey(secret, "pw")

	if err != nil {
		t.Fatalf("EncryptPrivateKey: %v", err)
	}

	if ek.Version != keyBlobVersion {
		t.Fatalf("new key version = %d, want %d", ek.Version, keyBlobVersion)
	}

	blob := ek.Marshal()

	if bytes.HasPrefix(blob, []byte(identityMagicLegacy)) {
		t.Fatal("new blob uses the legacy magic")
	}

	var back EncryptedKey

	if err := back.Unmarshal(blob); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	if back.Version != keyBlobVersion {
		t.Fatalf("unmarshalled version = %d, want %d", back.Version, keyBlobVersion)
	}

	got, err := back.Decrypt("pw")

	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}

	if !bytes.Equal(got, secret) {
		t.Fatal("round trip mismatch")
	}
}

// TestLegacyBlobStillDecrypts covers backward compatibility: a file sealed
// with the original KDF parameters (scrypt 2^15) keeps unlocking.
func TestLegacyBlobStillDecrypts(t *testing.T) {
	secret := []byte("legacy secret")

	ek, err := encryptPrivateKey(secret, "pw", keyBlobVersionLegacy)

	if err != nil {
		t.Fatalf("encryptPrivateKey: %v", err)
	}

	blob := ek.Marshal()

	if !bytes.HasPrefix(blob, []byte(identityMagicLegacy)) {
		t.Fatal("legacy blob does not carry the legacy magic")
	}

	var back EncryptedKey

	if err := back.Unmarshal(blob); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	if back.Version != keyBlobVersionLegacy {
		t.Fatalf("unmarshalled version = %d, want %d", back.Version, keyBlobVersionLegacy)
	}

	got, err := back.Decrypt("pw")

	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}

	if !bytes.Equal(got, secret) {
		t.Fatal("round trip mismatch")
	}
}

// TestDecryptRejectsWrongFormatVersion covers the cross-version guard: a
// blob presented with the wrong KDF parameters must fail (wrong derived key
// and GCM AAD), never silently decrypt.
func TestDecryptRejectsWrongFormatVersion(t *testing.T) {
	ek, err := EncryptPrivateKey([]byte("data"), "pw")

	if err != nil {
		t.Fatal(err)
	}

	ek.Version = keyBlobVersionLegacy

	if _, err := ek.Decrypt("pw"); err == nil {
		t.Fatal("decryption with the wrong format version succeeded")
	}
}

func TestCreatedAt(t *testing.T) {
	before := time.Now()
	kp, _ := GenerateKeyPair()
	after := time.Now()

	if kp.CreatedAt.Before(before) || kp.CreatedAt.After(after) {
		t.Fatalf("CreatedAt %v not within [%v, %v]", kp.CreatedAt, before, after)
	}
}
