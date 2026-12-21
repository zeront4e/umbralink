package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AddOptions configures a repository update ("fdroidrepo add").
type AddOptions struct {
	RepoDir   string
	Address   string
	APKPath   string
	Metadata  string
	IconPath  string
	KeyPath   string
	CertPath  string
	APKSigner string
	AAPT2     string
	// Keep is the number of newest versions to keep in the index (and on
	// disk). 0 keeps every version.
	Keep int
	// Timestamp overrides the index timestamp (unix milliseconds); 0 uses the
	// current time. Useful for reproducible builds and tests.
	Timestamp int64
	// Out receives the human-readable summary (nil discards it).
	Out io.Writer
}

// Add adds or updates an APK in the repository directory at opts.RepoDir.
// The directory is created when missing; an existing index-v2.json is read so
// earlier versions are preserved (subject to opts.Keep).
func Add(opts AddOptions) error {
	out := opts.Out
	if out == nil {
		out = io.Discard
	}

	if err := opts.validate(); err != nil {
		return err
	}

	apkSignerBin, aapt2Bin, err := resolveTools(opts.APKSigner, opts.AAPT2)
	if err != nil {
		return err
	}

	info, err := ReadAPKInfo(opts.APKPath, aapt2Bin, apkSignerBin)
	if err != nil {
		return err
	}

	meta, err := LoadMetadata(opts.Metadata)
	if err != nil {
		return err
	}

	pkg := meta.PackageName
	if pkg == "" {
		pkg = info.PackageName
	} else if pkg != info.PackageName {
		return fmt.Errorf("metadata packageName %q does not match the APK package %q", pkg, info.PackageName)
	}

	iconData, err := os.ReadFile(opts.IconPath)
	if err != nil {
		return fmt.Errorf("icon: %w", err)
	}

	if !bytes.HasPrefix(iconData, []byte("\x89PNG\r\n\x1a\n")) {
		return fmt.Errorf("icon %s is not a PNG file", opts.IconPath)
	}

	iconName := pkg + ".png"
	iconSHA := sha256Hex(iconData)
	iconSize := int64(len(iconData))

	state, err := loadRepoState(opts.RepoDir, pkg)
	if err != nil {
		return err
	}

	timestamp := opts.Timestamp
	if timestamp == 0 {
		timestamp = time.Now().UnixMilli()
	}

	// The client ignores an index whose entry timestamp is not newer than
	// the one it already has.
	if timestamp <= state.timestamp {
		timestamp = state.timestamp + 1
	}

	added := state.metadataAdded
	if added == 0 {
		added = timestamp
	}

	versions := make(map[string]versionV2, len(state.versions)+1)
	for k, v := range state.versions {
		versions[k] = v
	}

	apkName := filepath.Base(opts.APKPath)
	versions[info.SHA256] = newVersionV2(info, apkName, timestamp)

	var pruned []versionV2
	if opts.Keep > 0 {
		sorted := sortedVersions(versions)
		if len(sorted) > opts.Keep {
			pruned = sorted[opts.Keep:]
			for _, v := range pruned {
				delete(versions, v.File.SHA256)
			}
		}
	}

	repoDir := filepath.Clean(opts.RepoDir)
	if err := os.MkdirAll(filepath.Join(repoDir, "icons"), 0o755); err != nil {
		return err
	}

	// Copy the APK and the icon next to the index (skip the copy when the
	// source already is the destination file).
	apkDst := filepath.Join(repoDir, apkName)
	if !sameFile(opts.APKPath, apkDst) {
		if _, _, err := copyFileAtomic(opts.APKPath, apkDst, 0o644); err != nil {
			return fmt.Errorf("copy APK: %w", err)
		}
	}

	if err := writeFileAtomic(filepath.Join(repoDir, "icons", iconName), iconData, 0o644); err != nil {
		return fmt.Errorf("write icon: %w", err)
	}

	address := strings.TrimRight(opts.Address, "/")

	index2 := buildIndexV2(meta, address, pkg, iconName, iconSHA, iconSize, added, timestamp, versions)
	index2Bytes, err := marshalJSON(index2)
	if err != nil {
		return err
	}

	if err := writeFileAtomic(filepath.Join(repoDir, "index-v2.json"), index2Bytes, 0o644); err != nil {
		return err
	}

	index1 := buildIndexV1(meta, address, pkg, iconName, added, timestamp, versions)
	index1Bytes, err := marshalJSON(index1)
	if err != nil {
		return err
	}

	if err := writeFileAtomic(filepath.Join(repoDir, "index-v1.json"), index1Bytes, 0o644); err != nil {
		return err
	}

	entry := entryJSON{
		Timestamp: timestamp,
		Version:   metadataVersion,
		Index: entryIndex{
			Name:        "/index-v2.json",
			SHA256:      sha256Hex(index2Bytes),
			Size:        int64(len(index2Bytes)),
			NumPackages: 1,
		},
		Diffs: map[string]fileRef{},
	}

	entryBytes, err := marshalJSON(entry)
	if err != nil {
		return err
	}

	if err := writeFileAtomic(filepath.Join(repoDir, "entry.json"), entryBytes, 0o644); err != nil {
		return err
	}

	jars := []struct {
		jarPath   string
		innerName string
		data      []byte
	}{
		{"entry.jar", "entry.json", entryBytes},
		{"index-v1.jar", "index-v1.json", index1Bytes},
	}

	for _, j := range jars {
		jarPath := filepath.Join(repoDir, j.jarPath)
		if err := writeUnsignedJar(jarPath, j.innerName, j.data); err != nil {
			return err
		}

		if err := signJar(apkSignerBin, jarPath, opts.KeyPath, opts.CertPath); err != nil {
			return err
		}

		if err := verifySignedJar(jarPath, j.innerName, j.data); err != nil {
			return err
		}
	}

	// Delete APK files of versions that were pruned from the index. Only
	// plain file names inside the repo directory are removed.
	for _, v := range pruned {
		name := baseName(v.File.Name)
		if name == "" || name == apkName || !strings.HasSuffix(strings.ToLower(name), ".apk") {
			continue
		}

		path := filepath.Join(repoDir, name)
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove pruned APK %s: %w", name, err)
		}

		fmt.Fprintf(out, "pruned: %s (versionCode %d)\n", name, v.Manifest.VersionCode)
	}

	fmt.Fprintf(out, "F-Droid repository updated: %s\n", repoDir)
	fmt.Fprintf(out, "  package:  %s\n", pkg)
	fmt.Fprintf(out, "  version:  %s (versionCode %d)\n", info.VersionName, info.VersionCode)
	fmt.Fprintf(out, "  apk:      %s (%d bytes, sha256 %s)\n", apkName, info.Size, info.SHA256)
	fmt.Fprintf(out, "  signer:   %s\n", strings.Join(info.Signers, ", "))
	fmt.Fprintf(out, "  address:  %s\n", address)
	fmt.Fprintf(out, "  versions: %d\n", len(versions))

	return nil
}

func (o *AddOptions) validate() error {
	required := []struct {
		name  string
		value string
	}{
		{"--repo-dir", o.RepoDir},
		{"--address", o.Address},
		{"--apk", o.APKPath},
		{"--metadata", o.Metadata},
		{"--icon", o.IconPath},
		{"--key", o.KeyPath},
		{"--cert", o.CertPath},
	}

	for _, r := range required {
		if strings.TrimSpace(r.value) == "" {
			return usageError{fmt.Errorf("%s is required", r.name)}
		}
	}

	if o.Keep < 0 {
		return usageError{fmt.Errorf("--keep must not be negative")}
	}

	u, err := url.Parse(o.Address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("--address must be an http(s) URL, got %q", o.Address)
	}

	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("--address must not contain a query or fragment, got %q", o.Address)
	}

	return nil
}

// repoState is what is carried over from an existing index-v2.json.
type repoState struct {
	versions      map[string]versionV2
	metadataAdded int64
	timestamp     int64
}

func loadRepoState(repoDir, pkg string) (repoState, error) {
	state := repoState{versions: map[string]versionV2{}}

	path := filepath.Join(repoDir, "index-v2.json")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	} else if err != nil {
		return state, err
	}

	var idx indexV2
	if err := json.Unmarshal(data, &idx); err != nil {
		return state, fmt.Errorf("%s: %w", path, err)
	}

	for name := range idx.Packages {
		if name != pkg {
			return state, fmt.Errorf("%s: repository directory already contains package %q; one repository directory hosts a single app (use a separate --repo-dir)", path, name)
		}
	}

	state.timestamp = idx.Repo.Timestamp
	if p, ok := idx.Packages[pkg]; ok {
		state.metadataAdded = p.Metadata.Added
		for sha, v := range p.Versions {
			state.versions[sha] = v
		}
	}

	// The entry timestamp is what the client compares against; make sure a
	// newer index never gets a timestamp lower than a previous entry.
	if entryData, err := os.ReadFile(filepath.Join(repoDir, "entry.json")); err == nil {
		var entry entryJSON
		if err := json.Unmarshal(entryData, &entry); err == nil && entry.Timestamp > state.timestamp {
			state.timestamp = entry.Timestamp
		}
	}

	return state, nil
}

func marshalJSON(v any) ([]byte, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}

	return append(data, '\n'), nil
}

func sameFile(a, b string) bool {
	aa, err := filepath.Abs(a)
	if err != nil {
		return false
	}

	bb, err := filepath.Abs(b)
	if err != nil {
		return false
	}

	return aa == bb
}
