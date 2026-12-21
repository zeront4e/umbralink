package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Permission is one <uses-permission> entry of the APK manifest.
type Permission struct {
	Name          string
	MaxSDKVersion *int
}

// APKInfo is everything the repository index needs to know about an APK. It
// is read from the APK itself: the manifest facts come from
// "aapt2 dump badging", the signing certificate fingerprints from
// "apksigner verify --print-certs".
type APKInfo struct {
	PackageName      string
	VersionCode      int64
	VersionName      string
	MinSDKVersion    int
	TargetSDKVersion int
	Label            string
	Permissions      []Permission
	PermissionsSDK23 []Permission
	NativeCode       []string
	Features         []string
	Signers          []string // lowercase hex SHA-256 of each signer certificate
	Size             int64
	SHA256           string
}

var (
	// keyValueRe matches name='value' pairs on a badging line.
	keyValueRe = regexp.MustCompile(`([A-Za-z0-9_-]+)='([^']*)'`)
	// quotedRe matches every single-quoted value on a line ("native-code: 'arm64-v8a' 'armeabi-v7a'").
	quotedRe = regexp.MustCompile(`'([^']*)'`)
	// signerSHA256Re matches the apksigner --print-certs line carrying a
	// signer certificate's SHA-256 digest.
	signerSHA256Re = regexp.MustCompile(`^Signer #\d+ certificate SHA-256 digest:\s*([0-9a-fA-F]{64})\s*$`)
)

// ReadAPKInfo inspects apkPath with the given aapt2 and apksigner binaries.
func ReadAPKInfo(apkPath, aapt2, apksigner string) (APKInfo, error) {
	var info APKInfo

	badging, err := runTool(apksignerEnv(), aapt2, "dump", "badging", apkPath)
	if err != nil {
		return info, fmt.Errorf("aapt2 dump badging: %w", err)
	}

	info, err = parseBadging(badging)
	if err != nil {
		return info, fmt.Errorf("parse aapt2 badging of %s: %w", apkPath, err)
	}

	certs, err := runTool(apksignerEnv(), apksigner, "verify", "--print-certs", apkPath)
	if err != nil {
		return info, fmt.Errorf("apksigner verify --print-certs: %w", err)
	}

	info.Signers = parseSignerDigests(certs)
	if len(info.Signers) == 0 {
		return info, fmt.Errorf("apksigner reported no signer certificate SHA-256 digest for %s", apkPath)
	}

	info.Size, info.SHA256, err = fileSizeAndSHA256(apkPath)
	if err != nil {
		return info, err
	}

	return info, nil
}

// parseBadging parses the output of "aapt2 dump badging".
func parseBadging(out []byte) (APKInfo, error) {
	var info APKInfo
	sawPackage := false

	for _, raw := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}

		switch {
		case strings.HasPrefix(line, "package: "):
			fields := keyValueRe.FindAllStringSubmatch(line, -1)
			for _, m := range fields {
				switch m[1] {
				case "name":
					info.PackageName = m[2]
				case "versionCode":
					code, err := strconv.ParseInt(m[2], 10, 64)
					if err != nil {
						return info, fmt.Errorf("invalid versionCode %q", m[2])
					}

					info.VersionCode = code
				case "versionName":
					info.VersionName = m[2]
				}
			}

			sawPackage = true

		case strings.HasPrefix(line, "sdkVersion:"):
			info.MinSDKVersion = parseQuotedInt(strings.TrimPrefix(line, "sdkVersion:"))

		case strings.HasPrefix(line, "targetSdkVersion:"):
			info.TargetSDKVersion = parseQuotedInt(strings.TrimPrefix(line, "targetSdkVersion:"))

		case strings.HasPrefix(line, "application-label:"):
			if m := quotedRe.FindStringSubmatch(strings.TrimPrefix(line, "application-label:")); m != nil {
				info.Label = m[1]
			}

		case strings.HasPrefix(line, "uses-permission: "):
			info.Permissions = append(info.Permissions, parsePermission(line, "uses-permission: "))

		case strings.HasPrefix(line, "uses-permission-sdk-23: "):
			info.PermissionsSDK23 = append(info.PermissionsSDK23, parsePermission(line, "uses-permission-sdk-23: "))

		case strings.HasPrefix(line, "native-code:"):
			info.NativeCode = parseQuotedList(strings.TrimPrefix(line, "native-code:"))

		case strings.HasPrefix(line, "uses-feature: "):
			if name := parseField(strings.TrimPrefix(line, "uses-feature: "), "name"); name != "" {
				info.Features = append(info.Features, name)
			}
		}
	}

	if !sawPackage || info.PackageName == "" {
		return info, fmt.Errorf("no package name found in badging output")
	}

	if info.MinSDKVersion == 0 {
		info.MinSDKVersion = 1
	}

	if info.TargetSDKVersion == 0 {
		info.TargetSDKVersion = info.MinSDKVersion
	}

	return info, nil
}

func parsePermission(line, prefix string) Permission {
	rest := strings.TrimPrefix(line, prefix)
	p := Permission{Name: parseField(rest, "name")}

	if max := parseField(rest, "maxSdkVersion"); max != "" {
		if n, err := strconv.Atoi(max); err == nil {
			p.MaxSDKVersion = &n
		}
	}

	return p
}

func parseField(s, key string) string {
	fields := keyValueRe.FindAllStringSubmatch(s, -1)
	for _, m := range fields {
		if m[1] == key {
			return m[2]
		}
	}

	return ""
}

func parseQuotedInt(s string) int {
	m := quotedRe.FindStringSubmatch(s)
	if m == nil {
		return 0
	}

	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}

	return n
}

func parseQuotedList(s string) []string {
	var out []string

	for _, m := range quotedRe.FindAllStringSubmatch(s, -1) {
		if m[1] != "" {
			out = append(out, m[1])
		}
	}

	return out
}

// parseSignerDigests extracts the signer certificate SHA-256 digests from the
// output of "apksigner verify --print-certs".
func parseSignerDigests(out []byte) []string {
	var signers []string

	seen := map[string]bool{}

	for _, raw := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(raw)
		m := signerSHA256Re.FindStringSubmatch(line)
		if m == nil {
			continue
		}

		digest := strings.ToLower(m[1])
		if !seen[digest] {
			seen[digest] = true
			signers = append(signers, digest)
		}
	}

	return signers
}

// resolveTools locates apksigner and aapt2. Explicit paths win; otherwise
// apksigner is looked up on PATH and aapt2 is taken from the same build-tools
// directory as apksigner (falling back to PATH).
func resolveTools(apksigner, aapt2 string) (string, string, error) {
	apkSignerPath, err := resolveTool(apksigner, "apksigner")
	if err != nil {
		return "", "", err
	}

	if aapt2 == "" {
		// aapt2 ships next to apksigner in the SDK build-tools directory.
		sibling := filepath.Join(filepath.Dir(apkSignerPath), "aapt2")
		if isExecutable(sibling) {
			aapt2 = sibling
		}
	}

	aapt2Path, err := resolveTool(aapt2, "aapt2")
	if err != nil {
		return "", "", err
	}

	return apkSignerPath, aapt2Path, nil
}

func resolveTool(explicit, name string) (string, error) {
	if explicit == "" {
		p, err := exec.LookPath(name)
		if err != nil {
			return "", fmt.Errorf("%s not found in PATH (use --%s to point at it): %w", name, name, err)
		}

		return filepath.Abs(p)
	}

	p, err := exec.LookPath(explicit)
	if err != nil {
		return "", fmt.Errorf("%s: %w", explicit, err)
	}

	return filepath.Abs(p)
}

func isExecutable(path string) bool {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return false
	}

	return st.Mode()&0o111 != 0
}

// apksignerEnv returns the current environment, with $JAVA_HOME/bin prepended
// to PATH when JAVA_HOME is set but java is not on PATH yet (the apksigner
// launcher script execs "java" from PATH).
func apksignerEnv() []string {
	env := os.Environ()
	javaHome := os.Getenv("JAVA_HOME")
	if javaHome == "" {
		return env
	}

	javaBin := filepath.Join(javaHome, "bin")
	for i, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			parts := strings.Split(kv[len("PATH="):], string(os.PathListSeparator))
			for _, p := range parts {
				if p == javaBin {
					return env
				}
			}

			env[i] = "PATH=" + javaBin + string(os.PathListSeparator) + kv[len("PATH="):]
			return env
		}
	}

	return append(env, "PATH="+javaBin)
}

func runTool(env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Env = env

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s %s: %w: %s", filepath.Base(name), strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}

	return stdout.Bytes(), nil
}

// initMetadataSkeleton is the JSON document printed by "init-metadata".
type initMetadataSkeleton struct {
	PackageName     string   `json:"packageName"`
	Name            string   `json:"name"`
	Summary         string   `json:"summary"`
	Description     string   `json:"description"`
	License         string   `json:"license"`
	SourceCode      string   `json:"sourceCode"`
	IssueTracker    string   `json:"issueTracker"`
	WebSite         string   `json:"webSite"`
	Categories      []string `json:"categories"`
	AuthorName      string   `json:"authorName"`
	AuthorEmail     string   `json:"authorEmail"`
	RepoName        string   `json:"repoName"`
	RepoDescription string   `json:"repoDescription"`
}

func runInitMetadata(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("init-metadata", stderr)
	apkPath := fs.String("apk", "", "path to the APK to read (required)")
	aapt2Path := fs.String("aapt2", "", "path to aapt2 (default: sibling of apksigner, or PATH)")
	apksignerPath := fs.String("apksigner", "", "path to apksigner (default: PATH)")
	outPath := fs.String("out", "", "write the JSON to this file instead of stdout")
	fs.Usage = func() {
		fmt.Fprint(stderr, `Usage: fdroidrepo init-metadata --apk FILE [--out FILE] [--apksigner PATH] [--aapt2 PATH]

Prints a metadata JSON skeleton (pre-filled package name and application label)
to start a repository metadata file for an APK.
`)
		fs.PrintDefaults()
	}

	if err := parseFlags(fs, args); err != nil {
		return err
	}

	if *apkPath == "" {
		return usageError{fmt.Errorf("--apk is required")}
	}

	_, aapt2Bin, err := resolveTools(*apksignerPath, *aapt2Path)
	if err != nil {
		return err
	}

	out, err := runTool(apksignerEnv(), aapt2Bin, "dump", "badging", *apkPath)
	if err != nil {
		return fmt.Errorf("aapt2 dump badging: %w", err)
	}

	info, err := parseBadging(out)
	if err != nil {
		return fmt.Errorf("parse aapt2 badging of %s: %w", *apkPath, err)
	}

	label := info.Label
	if label == "" {
		label = info.PackageName
	}

	skeleton := initMetadataSkeleton{
		PackageName: info.PackageName,
		Name:        label,
		Categories:  []string{"Internet"},
	}

	data, err := json.MarshalIndent(skeleton, "", "  ")
	if err != nil {
		return err
	}

	data = append(data, '\n')
	if *outPath == "" {
		_, err = stdout.Write(data)
		return err
	}

	return writeFileAtomic(*outPath, data, 0o644)
}
