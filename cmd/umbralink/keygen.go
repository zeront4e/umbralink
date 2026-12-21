package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/security"
)

// runKeygen generates a client identity keypair, stores it encrypted in the
// identity file, and prints the public key for the server admin to configure.
// An existing identity file is never overwritten silently: with -force (or an
// explicit yes on a terminal) the old file is first backed up to
// <out>.bak-<timestamp>, otherwise the run is refused.
func runKeygen(args []string) {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)

	name := fs.String("name", "", "client name (required; must match the server configuration)")
	password := fs.String("password", "", "passphrase protecting the key (or set UMBRALINK_PASSWORD)")
	passwordStdin := fs.Bool("password-stdin", false, "read the passphrase from stdin")
	out := fs.String("out", "", "identity file path (default: platform config dir)")
	force := fs.Bool("force", false,
		"overwrite an existing identity file (the old file is backed up to <out>.bak-<timestamp> first; without -force an existing file is refused, except with an explicit yes on a terminal prompt)")

	fs.Parse(args)

	if *name == "" {
		fmt.Fprintln(os.Stderr, "error: -name is required")
		os.Exit(2)
	}

	store, err := client.NewIdentityStore(*out)

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	// The identity file is the only copy of the client's private key: a
	// silent overwrite would destroy the old keypair (and its key becomes
	// invalid on the server), so an existing file must be confirmed — and is
	// backed up — before it is replaced. This runs before the passphrase
	// prompt, so a refused overwrite is reported without asking for anything
	// else.
	if store.Exists() {
		interactive := false

		if st, err := os.Stdin.Stat(); err == nil {
			interactive = st.Mode()&os.ModeCharDevice != 0
		}

		ok, err := guardKeygenOverwrite(store.Path(), *force, interactive, os.Stdin, os.Stderr)

		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}

		if !ok {
			fmt.Fprintf(os.Stderr, "error: %s already exists; not overwritten (use -force, or answer yes to the prompt, to back it up and replace it)\n", store.Path())
			os.Exit(1)
		}
	}

	pw, err := resolvePassword(*password, *passwordStdin)

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	id, err := store.Generate(*name, pw)

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	pub := security.EncodePublicKey(id.PubKey)
	fp := security.PublicKeyFingerprint(id.PubKey)

	fmt.Printf("Keypair created for client %q\n", id.Name)
	fmt.Printf("Identity file:   %s\n", store.Path())
	fmt.Printf("Created:         %s\n", id.CreatedAt.Format("2006-01-02 15:04:05 MST"))
	fmt.Printf("Algorithm:       Ed25519 + ML-DSA-65 (hybrid post-quantum)\n")
	fmt.Printf("Public key:      %s\n", pub)
	fmt.Printf("Key fingerprint: %s\n", fp)
	fmt.Printf("Key ID:          %s\n", security.ShortKeyID(fp))
	fmt.Println()
	fmt.Println("Register this client on the server with:")
	fmt.Printf("  umbralink server client add -name %s -ip 127.0.42.2 -key %s\n", id.Name, pub)
	fmt.Println()
	fmt.Println("Or connect to the server's join endpoint (umbralink client -host <host> -path")
	fmt.Println("<join path>) and give the admin your key ID above to approve you.")
}

// guardKeygenOverwrite decides whether an existing identity file may be
// replaced. The old file is the only copy of the client's private key, so a
// confirmed replacement first copies it to <path>.bak-<unix seconds> in the
// same directory (0600). With force the backup and overwrite proceed
// unconditionally; without it, a non-interactive run is refused (a script
// must opt in explicitly) and a terminal asks y/N. It returns (true, nil) to
// proceed, (false, nil) when the user declined, or an error to abort.
func guardKeygenOverwrite(path string, force, interactive bool, in io.Reader, out io.Writer) (bool, error) {
	if !force && !interactive {
		return false, fmt.Errorf("%s already exists; re-run with -force to back it up and overwrite it", path)
	}

	if !force {
		fmt.Fprintf(out, "%s already exists. Back it up and overwrite? [y/N] ", path)

		line, err := readLine(in)

		if err != nil {
			return false, fmt.Errorf("read confirmation: %w", err)
		}

		line = strings.ToLower(strings.TrimSpace(line))

		if line != "y" && line != "yes" {
			return false, nil // declined
		}
	}

	data, err := os.ReadFile(path)

	if err != nil {
		return false, fmt.Errorf("read %s for backup: %w", path, err)
	}

	var backup string

	for attempt := 0; attempt < 100; attempt++ {
		suffix := fmt.Sprintf("%d-%d", time.Now().UnixNano(), attempt)
		candidate := fmt.Sprintf("%s.bak-%s", path, suffix)

		f, err := os.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)

		if errors.Is(err, os.ErrExist) {
			continue
		}

		if err != nil {
			return false, fmt.Errorf("back up %s to %s: %w", path, candidate, err)
		}

		if _, werr := f.Write(data); werr != nil {
			f.Close()
			os.Remove(candidate)
			return false, fmt.Errorf("back up %s to %s: %w", path, candidate, werr)
		}

		if cerr := f.Close(); cerr != nil {
			return false, fmt.Errorf("back up %s to %s: %w", path, candidate, cerr)
		}

		backup = candidate
		break
	}

	if backup == "" {
		return false, fmt.Errorf("back up %s: could not create a unique backup file", path)
	}

	fmt.Fprintf(out, "Existing identity backed up to %s\n", backup)

	return true, nil
}

// readLine reads one line of plain text (the overwrite confirmation answer).
func readLine(r io.Reader) (string, error) {
	s := bufio.NewScanner(r)

	if !s.Scan() {
		if err := s.Err(); err != nil {
			return "", err
		}

		return "", nil
	}

	return s.Text(), nil
}

// resolvePassword obtains a passphrase from flag, env, or an interactive
// terminal prompt.
func resolvePassword(password string, fromStdin bool) (string, error) {
	if password != "" {
		return password, nil
	}

	if env := os.Getenv("UMBRALINK_PASSWORD"); env != "" {
		return env, nil
	}

	if fromStdin {
		var b []byte

		b, err := readAllNoEcho(os.Stdin)

		if err != nil {
			return "", err
		}

		return string(trimCR(b)), nil
	}

	if stat, err := os.Stdin.Stat(); err == nil && stat != nil && (stat.Mode()&os.ModeCharDevice) != 0 {
		fmt.Fprint(os.Stderr, "Enter a passphrase to protect the key: ")

		pw, err := readLineNoEcho(os.Stdin)

		fmt.Fprintln(os.Stderr)

		if err != nil {
			return "", err
		}

		if pw == "" {
			return "", fmt.Errorf("passphrase must not be empty")
		}

		return pw, nil
	}

	return "", fmt.Errorf("provide -password, UMBRALINK_PASSWORD, or use -password-stdin (stdin is not a TTY)")
}

func trimCR(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}

	return b
}

// readLineNoEcho reads one line from a terminal without echoing.
func readLineNoEcho(stdin *os.File) (string, error) {
	b, err := term.ReadPassword(int(stdin.Fd()))

	if err != nil {
		return "", err
	}

	return string(trimCR(b)), nil
}

// readAllNoEcho reads all of r (plain read; use on already-unbuffered pipes).
func readAllNoEcho(r io.Reader) ([]byte, error) {
	return io.ReadAll(r)
}
