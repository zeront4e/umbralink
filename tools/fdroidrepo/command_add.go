package main

import (
	"fmt"
	"io"
)

func runAdd(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("add", stderr)

	var opts AddOptions

	fs.StringVar(&opts.RepoDir, "repo-dir", "", "repository directory to create/update (required)")
	fs.StringVar(&opts.Address, "address", "", "repository URL stored in the index, e.g. https://user.github.io/project/fdroid/repo (required)")
	fs.StringVar(&opts.APKPath, "apk", "", "APK file to add (required)")
	fs.StringVar(&opts.Metadata, "metadata", "", "metadata JSON file (required)")
	fs.StringVar(&opts.IconPath, "icon", "", "PNG app icon (required)")
	fs.StringVar(&opts.KeyPath, "key", "", "repository signing private key, PKCS#8 DER (required)")
	fs.StringVar(&opts.CertPath, "cert", "", "repository signing certificate, PEM or DER (required)")
	fs.StringVar(&opts.APKSigner, "apksigner", "", "apksigner binary (default: from PATH; aapt2 is taken from the same directory)")
	fs.StringVar(&opts.AAPT2, "aapt2", "", "aapt2 binary (default: next to apksigner, else from PATH)")
	fs.IntVar(&opts.Keep, "keep", 0, "keep only the N newest versions in the index and delete older APKs (0 keeps all)")
	fs.Int64Var(&opts.Timestamp, "timestamp", 0, "index timestamp in unix milliseconds (default: now; must stay newer than the previous index)")

	fs.Usage = func() {
		fmt.Fprint(stderr, `Usage: fdroidrepo add --repo-dir DIR --address URL --apk FILE --metadata FILE --icon PNG --key KEY --cert CERT [flags]

Adds (or replaces) an APK in the repository directory DIR, updates
index-v2.json/entry.json/index-v1.json with it, keeps the older versions found in
an existing index-v2.json, and writes the signed entry.jar and index-v1.jar.

The APK facts (package, versionCode, versionName, SDK versions, permissions,
native code, signer certificate) are read from the APK itself with aapt2 and
apksigner. Run this from the Android SDK build-tools environment or pass
--apksigner/--aapt2 explicitly.
`)
		fs.PrintDefaults()
	}

	if err := parseFlags(fs, args); err != nil {
		return err
	}

	opts.Out = stdout
	return Add(opts)
}
