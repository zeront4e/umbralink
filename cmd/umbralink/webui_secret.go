package main

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/zeront4e/umbralink/internal/server"
)

// webuiSecretLength is the length (in characters) of generated web UI
// passwords.
const webuiSecretLength = 64

// webuiSecretAlphabet is the character set for generated web UI passwords:
// unambiguous (no i/l/o, no I/L/O, no 0/1) and console-friendly.
const webuiSecretAlphabet = "abcdefghjkmnpqrstvwxzABCDEFGHJKMNPQRSTVWXYZ23456789"

// stdin is the source for the overwrite prompt (a variable so tests can
// feed it input without touching os.Stdin).
var stdin io.Reader = os.Stdin

// runWebuiSecret implements "umbralink server webui-secret": it generates a
// long random web UI password, prints it once to the console, and writes the
// hex SHA-256 of the password to the secret file (default
// server-webui-secret.txt in the working directory), so the plaintext never
// has to live on disk.
func runWebuiSecret(args []string) error {
	fs := flag.NewFlagSet("server webui-secret", flag.ExitOnError)

	file := fs.String("file", server.WebuiSecretFileName, "secret file to create (default: server-webui-secret.txt in the working directory)")

	fs.Parse(args)

	secret, err := generateWebuiSecret(webuiSecretLength)

	if err != nil {
		return fmt.Errorf("error: %w", err)
	}

	if _, statErr := os.Lstat(*file); statErr == nil {
		fmt.Fprintf(os.Stderr, "%s already exists. Overwrite? [y/N] ", *file)
		line, _ := bufio.NewReader(stdin).ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "y", "yes":
		default:
			return errors.New("aborted, existing secret file kept")
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("error: cannot check %s: %w", *file, statErr)
	}

	if err := writeWebuiSecretFile(*file, secret); err != nil {
		return fmt.Errorf("error: write %s: %w", *file, err)
	}

	fmt.Printf("Web UI password (shown once — store it safely):\n\n  %s\n\n", secret)
	fmt.Printf("SHA-256 hash written to %s (0600)\n", *file)
	fmt.Println("Use this password for web UI basic auth (any username).")

	return nil
}

// generateWebuiSecret returns n random characters from webuiSecretAlphabet.
func generateWebuiSecret(n int) (string, error) {
	// Reject bytes that fall outside the largest multiple of the alphabet
	// size that fits in a byte, so every character is equally likely (a
	// plain b % len(alphabet) would bias the first 256%len(alphabet) chars).
	accept := byte(256 - 256%len(webuiSecretAlphabet))

	out := make([]byte, n)

	i := 0

	for i < n {
		var b [16]byte

		if _, err := rand.Read(b[:]); err != nil {
			return "", fmt.Errorf("generate secret: %w", err)
		}

		for _, v := range b {
			if v < accept {
				out[i] = webuiSecretAlphabet[int(v)%len(webuiSecretAlphabet)]
				i++

				if i == n {
					break
				}
			}
		}
	}

	return string(out), nil
}

// writeWebuiSecretFile atomically writes the hex SHA-256 of secret to path
// with mode 0600 (temp file + rename, so a concurrent reader never sees a
// partial file).
func writeWebuiSecretFile(path, secret string) error {
	sum := sha256.Sum256([]byte(secret))
	content := hex.EncodeToString(sum[:]) + "\n"

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")

	if err != nil {
		return err
	}

	tmpName := tmp.Name()

	defer os.Remove(tmpName) // no-op after a successful rename

	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}

	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}

	if err := tmp.Close(); err != nil {
		return err
	}

	return os.Rename(tmpName, path)
}
