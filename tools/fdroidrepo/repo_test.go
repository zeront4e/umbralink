package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testMetadataJSON = `{
  "packageName": "io.example.app",
  "name": "Example",
  "summary": "An example app",
  "description": "A longer description.",
  "license": "MIT",
  "sourceCode": "https://example.com/src",
  "issueTracker": "https://example.com/issues",
  "categories": ["Internet"],
  "authorName": "Example Author",
  "repoName": "Example repo",
  "repoDescription": "Example builds"
}`

func jarEntries(t *testing.T, path string) map[string][]byte {
	t.Helper()

	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}

	defer zr.Close()

	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open entry %s: %v", f.Name, err)
		}

		data, err := io.ReadAll(rc)
		rc.Close()

		if err != nil {
			t.Fatalf("read entry %s: %v", f.Name, err)
		}

		out[f.Name] = data
	}

	return out
}

func mustStat(t *testing.T, path string) {
	t.Helper()

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected %s to exist: %v", path, err)
	}
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be absent, got err=%v", path, err)
	}
}

func TestAddCreatesRepository(t *testing.T) {
	tmp := t.TempDir()
	aapt2, apksigner := fakeTools(t)

	apkContent := "fake apk v1 bytes"
	apk := fixtureAPK(t, tmp, "example-v1.apk", 1, "1.0.0", apkContent, testSigner)
	metadata := writeTestMetadata(t, tmp, testMetadataJSON)
	icon := writeTestIcon(t, tmp)
	repoDir := filepath.Join(tmp, "repo")

	opts := addOptions(t, repoDir, apk, metadata, icon, aapt2, apksigner)
	opts.Timestamp = 1000

	var out bytes.Buffer
	opts.Out = &out

	if err := Add(opts); err != nil {
		t.Fatalf("Add: %v", err)
	}

	for _, name := range []string{
		"index-v2.json", "index-v1.json", "entry.json", "entry.jar", "index-v1.jar",
		"example-v1.apk", filepath.Join("icons", "io.example.app.png"),
	} {
		mustStat(t, filepath.Join(repoDir, name))
	}

	if !strings.Contains(out.String(), "F-Droid repository updated") {
		t.Errorf("summary missing: %q", out.String())
	}

	var idx indexV2
	index2Bytes := readJSONFile(t, filepath.Join(repoDir, "index-v2.json"), &idx)

	if idx.Repo.Address != "https://example.github.io/app/fdroid/repo" {
		t.Errorf("repo address = %q", idx.Repo.Address)
	}

	if idx.Repo.Timestamp != 1000 {
		t.Errorf("repo timestamp = %d", idx.Repo.Timestamp)
	}

	if idx.Repo.Name[defaultLocale] != "Example repo" || idx.Repo.Description[defaultLocale] != "Example builds" {
		t.Errorf("repo name/description = %v / %v", idx.Repo.Name, idx.Repo.Description)
	}

	if got := idx.Repo.Icon[defaultLocale]; got.Name != "/icons/io.example.app.png" || got.SHA256 == "" || got.Size == 0 {
		t.Errorf("repo icon = %+v", got)
	}

	pkg, ok := idx.Packages["io.example.app"]
	if !ok || len(idx.Packages) != 1 {
		t.Fatalf("packages = %v", idx.Packages)
	}

	meta := pkg.Metadata
	if meta.Name[defaultLocale] != "Example" || meta.Summary[defaultLocale] != "An example app" ||
		meta.Description[defaultLocale] != "A longer description." {
		t.Errorf("metadata texts = %+v", meta)
	}

	if meta.Added != 1000 || meta.LastUpdated != 1000 {
		t.Errorf("metadata timestamps = %d / %d", meta.Added, meta.LastUpdated)
	}

	if meta.License != "MIT" || meta.SourceCode != "https://example.com/src" || meta.IssueTracker != "https://example.com/issues" {
		t.Errorf("metadata fields = %+v", meta)
	}

	if meta.PreferredSigner != testSigner {
		t.Errorf("preferredSigner = %q", meta.PreferredSigner)
	}

	if len(meta.Categories) != 1 || meta.Categories[0] != "Internet" {
		t.Errorf("categories = %v", meta.Categories)
	}

	if got := meta.Icon[defaultLocale]; got.Name != "/icons/io.example.app.png" || got.SHA256 == "" || got.Size == 0 {
		t.Errorf("metadata icon = %+v", got)
	}

	apkSHA := sha256Hex([]byte(apkContent))
	ver, ok := pkg.Versions[apkSHA]
	if !ok || len(pkg.Versions) != 1 {
		t.Fatalf("versions = %v (want key %s)", pkg.Versions, apkSHA)
	}

	if ver.File.Name != "/example-v1.apk" || ver.File.SHA256 != apkSHA || ver.File.Size != int64(len(apkContent)) {
		t.Errorf("version file = %+v", ver.File)
	}

	if ver.Added != 1000 {
		t.Errorf("version added = %d", ver.Added)
	}

	m := ver.Manifest
	if m.VersionCode != 1 || m.VersionName != "1.0.0" {
		t.Errorf("version = %d %q", m.VersionCode, m.VersionName)
	}

	if m.UsesSdk == nil || m.UsesSdk.MinSDKVersion != 23 || m.UsesSdk.TargetSDKVersion != 35 {
		t.Errorf("usesSdk = %+v", m.UsesSdk)
	}

	if m.Signer == nil || len(m.Signer.SHA256) != 1 || m.Signer.SHA256[0] != testSigner || m.Signer.HasMultipleSigners {
		t.Errorf("signer = %+v", m.Signer)
	}

	if strings.Join(m.NativeCode, ",") != "arm64-v8a,armeabi-v7a" {
		t.Errorf("nativecode = %v", m.NativeCode)
	}

	if len(m.UsesPermission) != 2 || m.UsesPermission[0].Name != "android.permission.INTERNET" ||
		m.UsesPermission[0].MaxSDKVersion != nil ||
		m.UsesPermission[1].Name != "android.permission.WRITE_EXTERNAL_STORAGE" ||
		m.UsesPermission[1].MaxSDKVersion == nil || *m.UsesPermission[1].MaxSDKVersion != 28 {
		t.Errorf("usesPermission = %+v", m.UsesPermission)
	}

	if len(m.UsesPermissionSDK23) != 1 || m.UsesPermissionSDK23[0].Name != "android.permission.ACCESS_FINE_LOCATION" {
		t.Errorf("usesPermissionSdk23 = %+v", m.UsesPermissionSDK23)
	}

	if len(m.Features) != 1 || m.Features[0].Name != "android.hardware.camera" {
		t.Errorf("features = %+v", m.Features)
	}

	var entry entryJSON
	readJSONFile(t, filepath.Join(repoDir, "entry.json"), &entry)

	if entry.Timestamp != 1000 || entry.Version != metadataVersion {
		t.Errorf("entry timestamp/version = %d/%d", entry.Timestamp, entry.Version)
	}

	if entry.Index.Name != "/index-v2.json" || entry.Index.NumPackages != 1 ||
		entry.Index.SHA256 != sha256Hex(index2Bytes) || entry.Index.Size != int64(len(index2Bytes)) {
		t.Errorf("entry index = %+v", entry.Index)
	}

	if entry.Diffs == nil || len(entry.Diffs) != 0 {
		t.Errorf("entry diffs = %v", entry.Diffs)
	}

	// index-v1: check field names and the [name, maxSdk] permission shape.
	var rawV1 map[string]any
	readJSONFile(t, filepath.Join(repoDir, "index-v1.json"), &rawV1)

	repoV1Raw := rawV1["repo"].(map[string]any)
	if repoV1Raw["icon"] != "io.example.app.png" || repoV1Raw["address"] != "https://example.github.io/app/fdroid/repo" {
		t.Errorf("v1 repo = %v", repoV1Raw)
	}

	apps := rawV1["apps"].([]any)
	app := apps[0].(map[string]any)
	if app["suggestedVersionCode"] != "1" || app["suggestedVersionName"] != "1.0.0" ||
		app["license"] != "MIT" || app["icon"] != "io.example.app.png" {
		t.Errorf("v1 app = %v", app)
	}

	if _, has := app["description"]; !has {
		t.Errorf("v1 app missing description: %v", app)
	}

	pkgsRaw := rawV1["packages"].(map[string]any)
	list := pkgsRaw["io.example.app"].([]any)
	entryV1 := list[0].(map[string]any)

	if entryV1["apkName"] != "example-v1.apk" || entryV1["hash"] != apkSHA || entryV1["hashType"] != "sha256" ||
		entryV1["versionCode"] != float64(1) || entryV1["versionName"] != "1.0.0" ||
		entryV1["signer"] != testSigner {
		t.Errorf("v1 package = %v", entryV1)
	}

	perms := entryV1["uses-permission"].([]any)
	if len(perms) != 2 {
		t.Fatalf("v1 permissions = %v", perms)
	}

	first := perms[0].([]any)
	second := perms[1].([]any)
	if first[0] != "android.permission.INTERNET" || first[1] != nil {
		t.Errorf("v1 permission 0 = %v", first)
	}

	if second[0] != "android.permission.WRITE_EXTERNAL_STORAGE" || second[1] != float64(28) {
		t.Errorf("v1 permission 1 = %v", second)
	}

	// The signed JARs contain the exact JSON files on disk.
	entryJar := jarEntries(t, filepath.Join(repoDir, "entry.jar"))
	entryBytes, _ := os.ReadFile(filepath.Join(repoDir, "entry.json"))
	if !bytes.Equal(entryJar["entry.json"], entryBytes) {
		t.Errorf("entry.jar entry.json does not match entry.json on disk")
	}

	if _, ok := entryJar["META-INF/CERT.RSA"]; !ok {
		t.Errorf("entry.jar is not signed: %v", keysOf(entryJar))
	}

	v1Bytes, _ := os.ReadFile(filepath.Join(repoDir, "index-v1.json"))
	v1Jar := jarEntries(t, filepath.Join(repoDir, "index-v1.jar"))
	if !bytes.Equal(v1Jar["index-v1.json"], v1Bytes) {
		t.Errorf("index-v1.jar index-v1.json does not match index-v1.json on disk")
	}

	if _, ok := v1Jar["META-INF/CERT.SF"]; !ok {
		t.Errorf("index-v1.jar is not signed: %v", keysOf(v1Jar))
	}

	copied, err := os.ReadFile(filepath.Join(repoDir, "example-v1.apk"))
	if err != nil || string(copied) != apkContent {
		t.Errorf("copied APK mismatch: %v", err)
	}
}

func keysOf(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}

	return out
}

func TestAddPreservesVersionsAndPrunes(t *testing.T) {
	tmp := t.TempDir()
	aapt2, apksigner := fakeTools(t)

	metadata := writeTestMetadata(t, tmp, testMetadataJSON)
	icon := writeTestIcon(t, tmp)
	repoDir := filepath.Join(tmp, "repo")

	apk1 := fixtureAPK(t, tmp, "example-v1.apk", 1, "1.0.0", "apk v1", testSigner)
	apk2 := fixtureAPK(t, tmp, "example-v2.apk", 2, "2.0.0", "apk v2", testSigner)
	apk3 := fixtureAPK(t, tmp, "example-v3.apk", 3, "3.0.0", "apk v3", testSigner)
	apk4 := fixtureAPK(t, tmp, "example-v4.apk", 4, "4.0.0", "apk v4", testSigner)

	add := func(apk string, keep int, ts int64) string {
		t.Helper()

		opts := addOptions(t, repoDir, apk, metadata, icon, aapt2, apksigner)
		opts.Keep = keep
		opts.Timestamp = ts

		var out bytes.Buffer
		opts.Out = &out

		if err := Add(opts); err != nil {
			t.Fatalf("Add(%s): %v", apk, err)
		}

		return out.String()
	}

	add(apk1, 0, 1000)
	add(apk2, 0, 2000)

	var idx indexV2
	readJSONFile(t, filepath.Join(repoDir, "index-v2.json"), &idx)

	if n := len(idx.Packages["io.example.app"].Versions); n != 2 {
		t.Fatalf("versions after 2 adds = %d, want 2", n)
	}

	if added := idx.Packages["io.example.app"].Metadata.Added; added != 1000 {
		t.Errorf("metadata added = %d, want 1000 (carried over)", added)
	}

	if updated := idx.Packages["io.example.app"].Metadata.LastUpdated; updated != 2000 {
		t.Errorf("metadata lastUpdated = %d, want 2000", updated)
	}

	mustStat(t, filepath.Join(repoDir, "example-v1.apk"))

	// Adding v3 while keeping only the 2 newest versions prunes v1.
	out := add(apk3, 2, 3000)
	if !strings.Contains(out, "pruned: example-v1.apk") {
		t.Errorf("expected pruning notice, got %q", out)
	}

	idx = indexV2{}
	readJSONFile(t, filepath.Join(repoDir, "index-v2.json"), &idx)

	versions := idx.Packages["io.example.app"].Versions
	if len(versions) != 2 {
		t.Fatalf("versions after prune = %d, want 2", len(versions))
	}

	if _, ok := versions[sha256Hex([]byte("apk v2"))]; !ok {
		t.Errorf("v2 missing from index: %v", versions)
	}

	if _, ok := versions[sha256Hex([]byte("apk v3"))]; !ok {
		t.Errorf("v3 missing from index: %v", versions)
	}

	mustNotExist(t, filepath.Join(repoDir, "example-v1.apk"))
	mustStat(t, filepath.Join(repoDir, "example-v2.apk"))
	mustStat(t, filepath.Join(repoDir, "example-v3.apk"))

	// The index timestamp must always advance, even if asked for the same
	// timestamp again (clients ignore an index that is not newer).
	add(apk4, 0, 3000)

	var entry entryJSON
	readJSONFile(t, filepath.Join(repoDir, "entry.json"), &entry)
	if entry.Timestamp != 3001 {
		t.Errorf("entry timestamp = %d, want 3001", entry.Timestamp)
	}

	// index-v1 lists the versions newest first.
	var v1 indexV1
	readJSONFile(t, filepath.Join(repoDir, "index-v1.json"), &v1)
	pkgs := v1.Packages["io.example.app"]
	if len(pkgs) != 3 {
		t.Fatalf("v1 versions = %d, want 3", len(pkgs))
	}

	if pkgs[0].VersionCode != 4 || pkgs[1].VersionCode != 3 || pkgs[2].VersionCode != 2 {
		t.Errorf("v1 order = %d,%d,%d", pkgs[0].VersionCode, pkgs[1].VersionCode, pkgs[2].VersionCode)
	}

	if v1.Apps[0].SuggestedVersionCode != "4" || v1.Apps[0].SuggestedVersionName != "4.0.0" {
		t.Errorf("v1 suggested version = %s/%s", v1.Apps[0].SuggestedVersionCode, v1.Apps[0].SuggestedVersionName)
	}
}

func TestAddRejectsBadInput(t *testing.T) {
	tmp := t.TempDir()
	aapt2, apksigner := fakeTools(t)

	apk := fixtureAPK(t, tmp, "example-v1.apk", 1, "1.0.0", "apk v1", testSigner)
	metadata := writeTestMetadata(t, tmp, testMetadataJSON)
	icon := writeTestIcon(t, tmp)
	repoDir := filepath.Join(tmp, "repo")

	// Metadata package mismatch.
	wrongMeta := writeTestMetadata(t, t.TempDir(), `{
  "packageName": "io.other.app",
  "name": "Example", "summary": "s", "description": "d", "license": "MIT"
}`)
	opts := addOptions(t, repoDir, apk, wrongMeta, icon, aapt2, apksigner)
	if err := Add(opts); err == nil || !strings.Contains(err.Error(), "does not match the APK package") {
		t.Errorf("package mismatch err = %v", err)
	}

	// Invalid address.
	opts = addOptions(t, repoDir, apk, metadata, icon, aapt2, apksigner)
	opts.Address = "ftp://example.com/repo"
	if err := Add(opts); err == nil {
		t.Errorf("expected error for non-http address")
	}

	// Non-PNG icon.
	notPNG := writeFile(t, filepath.Join(tmp, "not.png"), "not a png")
	opts = addOptions(t, repoDir, apk, metadata, notPNG, aapt2, apksigner)
	if err := Add(opts); err == nil || !strings.Contains(err.Error(), "PNG") {
		t.Errorf("non-PNG icon err = %v", err)
	}

	// Missing required flag.
	opts = addOptions(t, repoDir, apk, metadata, icon, aapt2, apksigner)
	opts.RepoDir = ""
	if err := Add(opts); err == nil {
		t.Errorf("expected error for missing repo dir")
	}

	// A repo directory cannot host a second package.
	if err := Add(addOptions(t, repoDir, apk, metadata, icon, aapt2, apksigner)); err != nil {
		t.Fatalf("seed repo: %v", err)
	}

	otherAPK := fixtureAPK(t, tmp, "other-v1.apk", 1, "1.0.0", "other apk", testSigner)
	otherMeta := writeTestMetadata(t, tmp, `{
  "packageName": "io.other.app",
  "name": "Other", "summary": "s", "description": "d", "license": "MIT"
}`)
	// Make the fake APK report the io.other.app package instead.
	badging, err := os.ReadFile(otherAPK + ".badging")
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(otherAPK+".badging", []byte(strings.Replace(string(badging), "io.example.app", "io.other.app", 1)), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := Add(addOptions(t, repoDir, otherAPK, otherMeta, icon, aapt2, apksigner)); err == nil {
		t.Errorf("expected error when adding a second package to the same repo directory")
	}
}

func TestMetadataValidation(t *testing.T) {
	dir := t.TempDir()

	// Defaults for the repository name/description.
	m, err := LoadMetadata(writeTestMetadata(t, dir, `{
  "name": "Example", "summary": "An example app", "description": "d", "license": "MIT"
}`))
	if err != nil {
		t.Fatalf("LoadMetadata: %v", err)
	}

	if m.RepoName != "Example" || m.RepoDescription != "An example app" {
		t.Errorf("repo defaults = %q / %q", m.RepoName, m.RepoDescription)
	}

	cases := map[string]string{
		"unknown field":   `{"name":"E","summary":"s","description":"d","license":"MIT","bogus":1}`,
		"missing license": `{"name":"E","summary":"s","description":"d"}`,
		"missing summary": `{"name":"E","description":"d","license":"MIT"}`,
		"bad package":     `{"packageName":"nodot","name":"E","summary":"s","description":"d","license":"MIT"}`,
	}

	for name, content := range cases {
		path := writeFile(t, filepath.Join(t.TempDir(), "m.json"), content)
		if _, err := LoadMetadata(path); err == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}
}

func TestParseBadging(t *testing.T) {
	sample := `package: name='io.example.app' versionCode='42' versionName='1.2.3' platformBuildVersionName='14'
sdkVersion:'21'
targetSdkVersion:'36'
application-label:'Example'
uses-permission: name='android.permission.INTERNET'
uses-permission: name='android.permission.WRITE_EXTERNAL_STORAGE' maxSdkVersion='28'
uses-permission-sdk-23: name='android.permission.ACCESS_FINE_LOCATION'
  uses-feature: name='android.hardware.camera'
  uses-implied-feature: name='android.hardware.camera' reason='default'
native-code: 'arm64-v8a' 'armeabi-v7a'
`

	info, err := parseBadging([]byte(sample))
	if err != nil {
		t.Fatalf("parseBadging: %v", err)
	}

	if info.PackageName != "io.example.app" || info.VersionCode != 42 || info.VersionName != "1.2.3" {
		t.Errorf("package = %+v", info)
	}

	if info.MinSDKVersion != 21 || info.TargetSDKVersion != 36 || info.Label != "Example" {
		t.Errorf("sdk/label = %d/%d/%q", info.MinSDKVersion, info.TargetSDKVersion, info.Label)
	}

	if len(info.Permissions) != 2 || info.Permissions[1].MaxSDKVersion == nil || *info.Permissions[1].MaxSDKVersion != 28 {
		t.Errorf("permissions = %+v", info.Permissions)
	}

	if len(info.PermissionsSDK23) != 1 || len(info.Features) != 1 {
		t.Errorf("sdk23/features = %+v / %+v", info.PermissionsSDK23, info.Features)
	}

	if strings.Join(info.NativeCode, ",") != "arm64-v8a,armeabi-v7a" {
		t.Errorf("nativecode = %v", info.NativeCode)
	}

	if _, err := parseBadging([]byte("nothing useful\n")); err == nil {
		t.Errorf("expected error for badging without a package")
	}

	// Minimal badging: sdk defaults, no versionName.
	info, err = parseBadging([]byte("package: name='io.min.app' versionCode='1'\nsdkVersion:'23'\n"))
	if err != nil {
		t.Fatalf("parseBadging minimal: %v", err)
	}

	if info.VersionName != "" || info.TargetSDKVersion != 23 || info.MinSDKVersion != 23 {
		t.Errorf("minimal = %+v", info)
	}
}

func TestParseSignerDigests(t *testing.T) {
	out := `Verifies
Verified using v1 scheme (JAR signing): false
Signer #1 certificate DN: CN=gomobile
Signer #1 certificate SHA-256 digest: 7406E14B77B33749BDD9A52204F99C25BA1E88563A75EBF9C9F4C853E6973846
Signer #1 certificate SHA-1 digest: fe616cd98cebea6455508b6055400dae88f83f22
Signer #1 certificate MD5 digest: b7e6e91bea6693b34ecda0204831418d
`

	got := parseSignerDigests([]byte(out))
	if len(got) != 1 || got[0] != testSigner {
		t.Errorf("digests = %v", got)
	}

	if got := parseSignerDigests([]byte("no signer here\n")); len(got) != 0 {
		t.Errorf("digests on junk = %v", got)
	}
}

func TestCLI(t *testing.T) {
	tmp := t.TempDir()
	aapt2, apksigner := fakeTools(t)
	apk := fixtureAPK(t, tmp, "example-v1.apk", 1, "1.0.0", "apk v1", testSigner)

	var stdout, stderr bytes.Buffer

	// init-metadata without --apk is a usage error.
	if code := run([]string{"init-metadata"}, &stdout, &stderr); code != 2 {
		t.Errorf("init-metadata without --apk exit = %d", code)
	}

	// init-metadata prints a metadata skeleton.
	stdout.Reset()
	stderr.Reset()

	code := run([]string{"init-metadata", "--apk", apk, "--aapt2", aapt2, "--apksigner", apksigner}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("init-metadata exit = %d: %s", code, stderr.String())
	}

	var skeleton map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &skeleton); err != nil {
		t.Fatalf("init-metadata output is not JSON: %v (%q)", err, stdout.String())
	}

	if skeleton["packageName"] != "io.example.app" || skeleton["name"] != "Example" {
		t.Errorf("skeleton = %v", skeleton)
	}

	// Help and unknown commands.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"help"}, &stdout, &stderr); code != 0 {
		t.Errorf("help exit = %d", code)
	}

	if code := run([]string{"bogus"}, &stdout, &stderr); code != 2 {
		t.Errorf("unknown command exit = %d", code)
	}

	// add over the CLI.
	metadata := writeTestMetadata(t, tmp, testMetadataJSON)
	icon := writeTestIcon(t, tmp)
	key := writeFile(t, filepath.Join(tmp, "key.pk8"), "key")
	cert := writeFile(t, filepath.Join(tmp, "cert.pem"), "cert")
	repoDir := filepath.Join(tmp, "repo")

	stdout.Reset()
	stderr.Reset()

	code = run([]string{
		"add",
		"--repo-dir", repoDir,
		"--address", "https://example.github.io/app/fdroid/repo",
		"--apk", apk,
		"--metadata", metadata,
		"--icon", icon,
		"--key", key,
		"--cert", cert,
		"--apksigner", apksigner,
		"--aapt2", aapt2,
		"--timestamp", "1234",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("add exit = %d: %s", code, stderr.String())
	}

	mustStat(t, filepath.Join(repoDir, "entry.jar"))

	// Missing flags exit 2.
	stderr.Reset()

	code = run([]string{"add", "--repo-dir", repoDir}, &stdout, &stderr)
	if code != 2 {
		t.Errorf("add without flags exit = %d", code)
	}
}
