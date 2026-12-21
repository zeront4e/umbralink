package security

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestDecryptRejectsMalformedBlobWithoutPanic(t *testing.T) {
	e := EncryptedKey{Version: keyBlobVersion, Salt: make([]byte, saltLen), Nonce: make([]byte, 1), Ciphertext: make([]byte, 16)}

	if _, err := e.Decrypt("x"); err == nil {
		t.Fatal("malformed nonce was accepted")
	}

	e = EncryptedKey{Version: keyBlobVersion, Salt: make([]byte, saltLen), Nonce: make([]byte, nonceLen), Ciphertext: make([]byte, 15)}
	if _, err := e.Decrypt("x"); err == nil {
		t.Fatal("short ciphertext was accepted")
	}
}

func TestParsePublicKeyRejectsNonCanonicalAlias(t *testing.T) {
	kp, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}

	tok := EncodePublicKey(kp.PublicKey)

	// Flip one of the unused trailing base64 bits in the final character.
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	last := tok[len(tok)-1]
	idx := strings.IndexByte(alphabet, last)

	if idx < 0 || idx&0xf == 0xf {
		t.Fatal("unexpected base64 encoding shape")
	}

	alias := tok[:len(tok)-1] + string(alphabet[idx|1])

	if _, err := base64.RawStdEncoding.DecodeString(alias[len(keyTokenPrefix)+len(AlgorithmEd25519MLDSA65)+1:]); err != nil {
		t.Fatalf("test alias is not decodable non-strictly: %v", err)
	}

	if _, err := ParsePublicKey(alias); err == nil || errors.Is(err, nil) {
		t.Fatal("non-canonical public key alias was accepted")
	}
}
