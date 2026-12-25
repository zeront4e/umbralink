package security

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/scrypt"
)

// Identity encryption parameters. The private key is wrapped with AES-256-GCM
// under a key derived from the user's passphrase via scrypt. This works
// identically on every platform (Windows, Linux, Android). Platforms with a
// native credential store (e.g. Android keystore via Termux:API "keychain")
// can additionally protect the passphrase itself (see internal/platform).
//
// The format carries a version: v1 files (the original layout) derive their
// wrap key with scrypt N=2^15, v2 files use the stronger N=2^17 (r=8, p=1,
// ~134 MiB of scratch memory per derivation - a one-off allocation at unlock
// time, affordable even on phones). v3 keeps the v2 KDF and marks the
// post-quantum plaintext layout (composite seed). Existing files keep
// unlocking with their own parameters. Only newly generated keys use the
// current version.
const (
	// keyBlobVersionLegacy is the original format (scrypt N=2^15).
	keyBlobVersionLegacy = 1
	// keyBlobVersionStrong is the intermediate format (scrypt N=2^17).
	keyBlobVersionStrong = 2
	// keyBlobVersion is the format written by EncryptPrivateKey today
	// (scrypt N=2^17, composite seed plaintext).
	keyBlobVersion = 3

	// identityMagicLegacy marks the legacy blob layout.
	identityMagicLegacy = "PKVPKEY1"
	// identityMagicStrong marks the v2 blob layout.
	identityMagicStrong = "PKVPKEY2"
	// identityMagic marks the current blob layout.
	identityMagic = "PKVPKEY3"

	scryptR = 8
	scryptP = 1
	keyLen  = 32

	saltLen  = 16
	nonceLen = 12
)

// Composite identity algorithm identifiers and sizes. A client identity is the
// concatenation of a classical Ed25519 key and a post-quantum ML-DSA-65 key;
// signatures are the concatenation of both signatures. Authentication requires
// both to verify, so breaking a client identity requires breaking both
// schemes.
const (
	// AlgorithmEd25519MLDSA65 is the composite identity algorithm id.
	AlgorithmEd25519MLDSA65 = "ed25519+ml-dsa-65"

	// Ed25519SeedSize is the size of the Ed25519 seed half of a private key.
	Ed25519SeedSize = ed25519.SeedSize // 32
	// MLDSASeedSize is the size of the ML-DSA-65 private key seed.
	MLDSASeedSize = mldsa.PrivateKeySize // 32
	// PrivKeySize is the size of a composite private key seed:
	// ed25519 seed || ml-dsa-65 seed.
	PrivKeySize = Ed25519SeedSize + MLDSASeedSize // 64

	// Ed25519PubSize is the size of a raw Ed25519 public key.
	Ed25519PubSize = ed25519.PublicKeySize // 32
	// MLDSAPubSize is the size of a raw ML-DSA-65 public key.
	MLDSAPubSize = mldsa.MLDSA65PublicKeySize // 1952
	// PubKeySize is the size of a composite public key:
	// ed25519 pub || ml-dsa-65 pub.
	PubKeySize = Ed25519PubSize + MLDSAPubSize // 1984

	// Ed25519SigSize is the size of an Ed25519 signature.
	Ed25519SigSize = ed25519.SignatureSize // 64
	// MLDSASigSize is the size of an ML-DSA-65 signature.
	MLDSASigSize = mldsa.MLDSA65SignatureSize // 3309
	// SignatureSize is the size of a composite signature:
	// ed25519 sig || ml-dsa-65 sig.
	SignatureSize = Ed25519SigSize + MLDSASigSize // 3373
)

// Token prefixes. Public keys and signatures travel as single-line strings in
// JSON/YAML, so the algorithm is carried in the value itself: a future
// algorithm can be added without ambiguity, and a wrong-length or wrong-
// algorithm value is rejected with a clear error.
const (
	keyTokenPrefix = "umbralink-key-v1:"
	sigTokenPrefix = "umbralink-sig-v1:"

	// fingerprintDomain separates identity fingerprints from other hashes.
	fingerprintDomain = "umbralink-key-fingerprint-v1\x00"

	// mlDSAContext is the ML-DSA domain-separation context. It is constant
	// for every signature this package produces; callers additionally prefix
	// their messages with a purpose string.
	mlDSAContext = "umbralink-v1"
)

// scryptCost returns the scrypt memory cost parameter (2^N) for a blob
// version.
func scryptCost(version int) int {
	if version == keyBlobVersionLegacy {
		return 1 << 15
	}

	return 1 << 17
}

// blobMagic returns the magic (and GCM AAD) for a blob version.
func blobMagic(version int) string {
	switch version {
	case keyBlobVersionLegacy:
		return identityMagicLegacy
	case keyBlobVersionStrong:
		return identityMagicStrong
	default:
		return identityMagic
	}
}

// KeyPair is a composite Ed25519 + ML-DSA-65 keypair used for client
// authentication.
type KeyPair struct {
	// PrivateKey is the 64-byte composite seed:
	// ed25519 seed (32) || ml-dsa-65 seed (32).
	PrivateKey []byte
	// PublicKey is the 1984-byte composite key:
	// ed25519 public key (32) || ml-dsa-65 public key (1952).
	PublicKey []byte
	CreatedAt time.Time
}

// GenerateKeyPair creates a fresh composite keypair.
func GenerateKeyPair() (KeyPair, error) {
	_, edPriv, err := ed25519.GenerateKey(rand.Reader)

	if err != nil {
		return KeyPair{}, fmt.Errorf("generate ed25519 key: %w", err)
	}

	mlPriv, err := mldsa.GenerateKey(mldsa.MLDSA65())

	if err != nil {
		return KeyPair{}, fmt.Errorf("generate ml-dsa-65 key: %w", err)
	}

	priv := make([]byte, 0, PrivKeySize)

	priv = append(priv, edPriv.Seed()...)
	priv = append(priv, mlPriv.Bytes()...)

	pub := make([]byte, 0, PubKeySize)

	pub = append(pub, edPriv.Public().(ed25519.PublicKey)...)
	pub = append(pub, mlPriv.PublicKey().Bytes()...)

	return KeyPair{
		PrivateKey: priv,
		PublicKey:  pub,
		CreatedAt:  time.Now(),
	}, nil
}

// SplitPrivateKey splits a composite private key seed into its Ed25519 seed
// and ML-DSA-65 seed halves.
func SplitPrivateKey(priv []byte) (edSeed, mlSeed []byte, err error) {
	if len(priv) != PrivKeySize {
		return nil, nil, fmt.Errorf("invalid private key length %d (want %d)", len(priv), PrivKeySize)
	}

	return priv[:Ed25519SeedSize], priv[Ed25519SeedSize:], nil
}

// SplitPublicKey splits a composite public key into its Ed25519 and ML-DSA-65
// halves.
func SplitPublicKey(pub []byte) (edPub []byte, mlPub []byte, err error) {
	if len(pub) != PubKeySize {
		return nil, nil, fmt.Errorf("invalid public key length %d (want %d)", len(pub), PubKeySize)
	}

	return pub[:Ed25519PubSize], pub[Ed25519PubSize:], nil
}

// MLDSAPrivateKey returns the ML-DSA-65 private key of a composite seed.
func MLDSAPrivateKey(priv []byte) (*mldsa.PrivateKey, error) {
	_, seed, err := SplitPrivateKey(priv)

	if err != nil {
		return nil, err
	}

	key, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed)

	if err != nil {
		return nil, fmt.Errorf("load ml-dsa-65 private key: %w", err)
	}

	return key, nil
}

// MLDSAPublicKey returns the ML-DSA-65 public key of a composite public key.
func MLDSAPublicKey(pub []byte) (*mldsa.PublicKey, error) {
	_, raw, err := SplitPublicKey(pub)

	if err != nil {
		return nil, err
	}

	key, err := mldsa.NewPublicKey(mldsa.MLDSA65(), raw)

	if err != nil {
		return nil, fmt.Errorf("load ml-dsa-65 public key: %w", err)
	}

	return key, nil
}

// ParsePublicKey decodes a composite public key token
// ("umbralink-key-v1:ed25519+ml-dsa-65:<base64>").
func ParsePublicKey(token string) ([]byte, error) {
	token = strings.TrimSpace(token)

	rest, ok := strings.CutPrefix(token, keyTokenPrefix)

	if !ok {
		return nil, errors.New("invalid public key: missing token prefix (expected " + keyTokenPrefix + AlgorithmEd25519MLDSA65 + ":...)")
	}

	alg, b64, ok := strings.Cut(rest, ":")

	if !ok {
		return nil, errors.New("invalid public key token: missing algorithm separator")
	}

	if alg != AlgorithmEd25519MLDSA65 {
		return nil, fmt.Errorf("unsupported public key algorithm %q (want %q)", alg, AlgorithmEd25519MLDSA65)
	}

	if maxLen := base64.RawStdEncoding.EncodedLen(PubKeySize); len(b64) > maxLen {
		return nil, fmt.Errorf("invalid public key length: encoding has %d characters (max %d)", len(b64), maxLen)
	}

	key, err := base64.RawStdEncoding.Strict().DecodeString(b64)

	if err != nil {
		return nil, fmt.Errorf("invalid public key encoding: %w", err)
	}

	if len(key) != PubKeySize {
		return nil, fmt.Errorf("invalid public key length %d (want %d)", len(key), PubKeySize)
	}

	if EncodePublicKey(key) != token {
		return nil, errors.New("invalid public key token: non-canonical encoding")
	}

	// Validate the ML-DSA encoding too: a composite key whose second half is
	// not a valid ML-DSA-65 key would otherwise fail only at verification.
	if _, err := MLDSAPublicKey(key); err != nil {
		return nil, err
	}

	return key, nil
}

// EncodePublicKey encodes a raw composite public key as a token.
func EncodePublicKey(pub []byte) string {
	return keyTokenPrefix + AlgorithmEd25519MLDSA65 + ":" + base64.RawStdEncoding.EncodeToString(pub)
}

// Sign signs msg with the composite private key (the 64-byte seed) and returns
// the composite signature token. Both halves sign the same message.
func Sign(privKey []byte, msg []byte) (string, error) {
	edSeed, _, err := SplitPrivateKey(privKey)

	if err != nil {
		return "", err
	}

	edSig := ed25519.Sign(ed25519.NewKeyFromSeed(edSeed), msg)

	mlKey, err := MLDSAPrivateKey(privKey)

	if err != nil {
		return "", err
	}

	mlSig, err := mlKey.Sign(nil, msg, &mldsa.Options{Context: mlDSAContext})

	if err != nil {
		return "", fmt.Errorf("ml-dsa-65 sign: %w", err)
	}

	raw := make([]byte, 0, SignatureSize)

	raw = append(raw, edSig...)
	raw = append(raw, mlSig...)

	return sigTokenPrefix + AlgorithmEd25519MLDSA65 + ":" + base64.RawStdEncoding.EncodeToString(raw), nil
}

// ParseSignature decodes a composite signature token.
func ParseSignature(token string) ([]byte, error) {
	token = strings.TrimSpace(token)

	rest, ok := strings.CutPrefix(token, sigTokenPrefix)

	if !ok {
		return nil, errors.New("invalid signature: missing token prefix")
	}

	alg, b64, ok := strings.Cut(rest, ":")

	if !ok {
		return nil, errors.New("invalid signature token: missing algorithm separator")
	}

	if alg != AlgorithmEd25519MLDSA65 {
		return nil, fmt.Errorf("unsupported signature algorithm %q (want %q)", alg, AlgorithmEd25519MLDSA65)
	}

	if maxLen := base64.RawStdEncoding.EncodedLen(SignatureSize); len(b64) > maxLen {
		return nil, fmt.Errorf("invalid signature length: encoding has %d characters (max %d)", len(b64), maxLen)
	}

	sig, err := base64.RawStdEncoding.Strict().DecodeString(b64)

	if err != nil {
		return nil, fmt.Errorf("invalid signature encoding: %w", err)
	}

	if len(sig) != SignatureSize {
		return nil, fmt.Errorf("invalid signature length %d (want %d)", len(sig), SignatureSize)
	}

	if sigTokenPrefix+AlgorithmEd25519MLDSA65+":"+base64.RawStdEncoding.EncodeToString(sig) != token {
		return nil, errors.New("invalid signature token: non-canonical encoding")
	}

	return sig, nil
}

// VerifySignature checks a composite signature token. Both halves must verify.
func VerifySignature(pubKey, msg []byte, sigToken string) error {
	sig, err := ParseSignature(sigToken)

	if err != nil {
		return err
	}

	edPub, mlPub, err := SplitPublicKey(pubKey)

	if err != nil {
		return err
	}

	if !ed25519.Verify(ed25519.PublicKey(edPub), msg, sig[:Ed25519SigSize]) {
		return errors.New("signature verification failed (ed25519)")
	}

	key, err := mldsa.NewPublicKey(mldsa.MLDSA65(), mlPub)

	if err != nil {
		return fmt.Errorf("invalid ml-dsa-65 public key: %w", err)
	}

	if err := mldsa.Verify(key, msg, sig[Ed25519SigSize:], &mldsa.Options{Context: mlDSAContext}); err != nil {
		return fmt.Errorf("signature verification failed (ml-dsa-65): %w", err)
	}

	return nil
}

// PublicKeyFingerprint returns the base64 (RawStdEncoding) SHA-256 hash of a
// raw composite public key - a stable identifier for UI display and out-of-
// band comparison. The hash is domain-separated so it can never be confused
// with a hash of some other value.
func PublicKeyFingerprint(pub []byte) string {
	h := sha256.New()

	h.Write([]byte(fingerprintDomain))
	h.Write(pub)

	return base64.RawStdEncoding.EncodeToString(h.Sum(nil))
}

// ShortKeyID returns a short, human-friendly identifier derived from a key
// fingerprint (its first 12 characters). It is used out-of-band so a user
// can tell an admin which recorded join request matches their key.
func ShortKeyID(fingerprint string) string {
	if len(fingerprint) < 12 {
		return fingerprint
	}

	return fingerprint[:12]
}

// EncryptedKey is a password-wrapped secret (used for the private key).
//
// Layout: magic | salt | nonce | ciphertext (AES-256-GCM, AAD = magic).
type EncryptedKey struct {
	// Version is the KDF parameters the ciphertext was sealed with
	// (keyBlobVersionLegacy, keyBlobVersionStrong or keyBlobVersion). Zero
	// means legacy, so blobs built before the version existed keep
	// decrypting with the original parameters.
	Version    int
	Salt       []byte
	Nonce      []byte
	Ciphertext []byte
}

// version returns the blob version, treating the zero value as legacy.
func (e EncryptedKey) version() int {
	switch e.Version {
	case keyBlobVersion, keyBlobVersionStrong:
		return e.Version
	default:
		return keyBlobVersionLegacy
	}
}

// Marshal encodes the blob for storage.
func (e EncryptedKey) Marshal() []byte {
	magic := blobMagic(e.version())

	out := make([]byte, 0, len(magic)+len(e.Salt)+len(e.Nonce)+len(e.Ciphertext)+16)

	out = append(out, magic...)
	out = append(out, e.Salt...)
	out = append(out, e.Nonce...)
	out = append(out, e.Ciphertext...)

	return out
}

// Unmarshal parses a blob produced by Marshal (any format. The magic selects
// the KDF parameters used to decrypt it).
func (e *EncryptedKey) Unmarshal(data []byte) error {
	var magic string

	switch {
	case bytes.HasPrefix(data, []byte(identityMagic)):
		magic = identityMagic
		e.Version = keyBlobVersion
	case bytes.HasPrefix(data, []byte(identityMagicStrong)):
		magic = identityMagicStrong
		e.Version = keyBlobVersionStrong
	case bytes.HasPrefix(data, []byte(identityMagicLegacy)):
		magic = identityMagicLegacy
		e.Version = keyBlobVersionLegacy
	default:
		return errors.New("unknown encrypted blob format")
	}

	if len(data) < len(magic)+saltLen+nonceLen {
		return errors.New("encrypted blob too short")
	}

	off := len(magic)

	e.Salt = append([]byte(nil), data[off:off+saltLen]...)
	off += saltLen

	e.Nonce = append([]byte(nil), data[off:off+nonceLen]...)
	off += nonceLen

	e.Ciphertext = append([]byte(nil), data[off:]...)

	return nil
}

// EncryptPrivateKey wraps plaintext with a passphrase-derived key using the
// current (strongest) format parameters.
func EncryptPrivateKey(plaintext []byte, password string) (EncryptedKey, error) {
	return encryptPrivateKey(plaintext, password, keyBlobVersion)
}

// encryptPrivateKey wraps plaintext with a passphrase-derived key using the
// given blob version's KDF parameters.
func encryptPrivateKey(plaintext []byte, password string, version int) (EncryptedKey, error) {
	salt := make([]byte, saltLen)

	if _, err := rand.Read(salt); err != nil {
		return EncryptedKey{}, err
	}

	derived, err := deriveKey(password, salt, version)

	if err != nil {
		return EncryptedKey{}, err
	}

	block, err := aes.NewCipher(derived)

	if err != nil {
		return EncryptedKey{}, err
	}

	gcm, err := cipher.NewGCM(block)

	if err != nil {
		return EncryptedKey{}, err
	}

	nonce := make([]byte, nonceLen)

	if _, err := rand.Read(nonce); err != nil {
		return EncryptedKey{}, err
	}

	ct := gcm.Seal(nil, nonce, plaintext, []byte(blobMagic(version)))

	return EncryptedKey{Version: version, Salt: salt, Nonce: nonce, Ciphertext: ct}, nil
}

// Decrypt reverses EncryptPrivateKey. A wrong passphrase yields an error.
func (e EncryptedKey) Decrypt(password string) ([]byte, error) {
	if len(e.Salt) != saltLen || len(e.Nonce) != nonceLen {
		return nil, errors.New("encrypted blob has invalid salt/nonce length")
	}

	if len(e.Ciphertext) < 16 {
		return nil, errors.New("encrypted blob too short")
	}

	derived, err := deriveKey(password, e.Salt, e.version())

	if err != nil {
		return nil, err
	}

	block, err := aes.NewCipher(derived)

	if err != nil {
		return nil, err
	}

	gcm, err := cipher.NewGCM(block)

	if err != nil {
		return nil, err
	}

	pt, err := gcm.Open(nil, e.Nonce, e.Ciphertext, []byte(blobMagic(e.version())))

	if err != nil {
		return nil, errors.New("decryption failed (wrong password or corrupted data)")
	}

	return pt, nil
}

func deriveKey(password string, salt []byte, version int) ([]byte, error) {
	key, err := scrypt.Key([]byte(password), salt, scryptCost(version), scryptR, scryptP, keyLen)

	if err != nil {
		return nil, fmt.Errorf("derive key: %w", err)
	}

	return key, nil
}
