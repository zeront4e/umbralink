// Command fdroidrepo builds and signs a self-hosted, F-Droid-compatible
// repository for a prebuilt Android APK.
//
// It generates both index formats the F-Droid client understands: index-v2
// (entry.jar -> entry.json -> index-v2.json) and the legacy index-v1 fallback
// (index-v1.jar -> index-v1.json). The index JARs are signed with a dedicated
// repository signing key; the APK keeps its own application signature.
//
// The tool has no dependencies outside the Go standard library. It uses the
// Android SDK build-tools (aapt2 and apksigner) to read the APK and to sign
// the index JARs.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

const usageText = `fdroidrepo - build and sign a self-hosted F-Droid repository

Usage:
  fdroidrepo add [flags]            add or update an APK in a repository directory
  fdroidrepo init-metadata [flags]  print a metadata JSON skeleton for an APK
  fdroidrepo help                   show this help

Run "fdroidrepo add -h" or "fdroidrepo init-metadata -h" for the flags of a
command. The full manual, including the metadata file format and a walkthrough
for hosting on GitHub Pages, is in the README next to this source.

Exit status: 0 on success, 1 on failure, 2 on usage errors.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	switch args[0] {
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usageText)
		return 0

	case "add":
		err := runAdd(args[1:], stdout, stderr)
		return exitCode(err, stderr)

	case "init-metadata":
		err := runInitMetadata(args[1:], stdout, stderr)
		return exitCode(err, stderr)

	default:
		fmt.Fprintf(stderr, "fdroidrepo: unknown command %q\n\n%s", args[0], usageText)
		return 2
	}
}

// usageError marks a command-line usage problem (exit status 2). The flag
// package reports its own parse errors, which are treated the same way.
type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

func exitCode(err error, stderr io.Writer) int {
	if err == nil {
		return 0
	}

	var ue usageError
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}

	if errors.As(err, &ue) {
		fmt.Fprintf(stderr, "fdroidrepo: %v\n", err)
		return 2
	}

	fmt.Fprintf(stderr, "fdroidrepo: %v\n", err)
	return 1
}

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("fdroidrepo "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func parseFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}

		return usageError{err: err}
	}

	if fs.NArg() > 0 {
		return usageError{fmt.Errorf("unexpected argument %q", fs.Arg(0))}
	}

	return nil
}
