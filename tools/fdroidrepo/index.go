package main

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

// The index formats below mirror what the F-Droid client deserializes
// (fdroidclient: IndexV2.kt / IndexV1.kt). Field names and defaults must stay
// compatible; see references/fdroid-format.md in the skill.

const (
	defaultLocale = "en-US"

	// metadataVersion is the "version" value found in entry.json and the
	// index-v1 repo section (fdroidserver's METADATA_VERSION).
	metadataVersion = 30000
)

type fileRef struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// entryIndex is the "index" object of entry.json (EntryFileV2).
type entryIndex struct {
	Name        string `json:"name"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	NumPackages int    `json:"numPackages"`
}

type entryJSON struct {
	Timestamp int64              `json:"timestamp"`
	Version   int64              `json:"version"`
	Index     entryIndex         `json:"index"`
	Diffs     map[string]fileRef `json:"diffs"`
}

type indexV2 struct {
	Repo     repoV2               `json:"repo"`
	Packages map[string]packageV2 `json:"packages"`
}

type repoV2 struct {
	Name        map[string]string  `json:"name"`
	Description map[string]string  `json:"description"`
	Icon        map[string]fileRef `json:"icon"`
	Address     string             `json:"address"`
	Timestamp   int64              `json:"timestamp"`
}

type packageV2 struct {
	Metadata metadataV2           `json:"metadata"`
	Versions map[string]versionV2 `json:"versions"`
}

type metadataV2 struct {
	Name            map[string]string  `json:"name,omitempty"`
	Summary         map[string]string  `json:"summary,omitempty"`
	Description     map[string]string  `json:"description,omitempty"`
	Added           int64              `json:"added"`
	LastUpdated     int64              `json:"lastUpdated"`
	WebSite         string             `json:"webSite,omitempty"`
	License         string             `json:"license,omitempty"`
	SourceCode      string             `json:"sourceCode,omitempty"`
	IssueTracker    string             `json:"issueTracker,omitempty"`
	PreferredSigner string             `json:"preferredSigner,omitempty"`
	Categories      []string           `json:"categories,omitempty"`
	AuthorName      string             `json:"authorName,omitempty"`
	AuthorEmail     string             `json:"authorEmail,omitempty"`
	AuthorWebSite   string             `json:"authorWebSite,omitempty"`
	Donate          []string           `json:"donate,omitempty"`
	Icon            map[string]fileRef `json:"icon,omitempty"`
}

type versionV2 struct {
	Added    int64      `json:"added"`
	File     fileRef    `json:"file"`
	Manifest manifestV2 `json:"manifest"`
}

type manifestV2 struct {
	VersionName         string         `json:"versionName"`
	VersionCode         int64          `json:"versionCode"`
	UsesSdk             *usesSdkV2     `json:"usesSdk,omitempty"`
	Signer              *signerV2      `json:"signer,omitempty"`
	UsesPermission      []permissionV2 `json:"usesPermission,omitempty"`
	UsesPermissionSDK23 []permissionV2 `json:"usesPermissionSdk23,omitempty"`
	NativeCode          []string       `json:"nativecode,omitempty"`
	Features            []featureV2    `json:"features,omitempty"`
}

type usesSdkV2 struct {
	MinSDKVersion    int `json:"minSdkVersion"`
	TargetSDKVersion int `json:"targetSdkVersion"`
}

type signerV2 struct {
	SHA256             []string `json:"sha256"`
	HasMultipleSigners bool     `json:"hasMultipleSigners,omitempty"`
}

type permissionV2 struct {
	Name          string `json:"name"`
	MaxSDKVersion *int   `json:"maxSdkVersion,omitempty"`
}

type featureV2 struct {
	Name string `json:"name"`
}

type permissionV1 struct {
	Name          string
	MaxSDKVersion *int
}

// MarshalJSON encodes a permission as the [name, maxSdkVersion] pair the
// index-v1 format uses.
func (p permissionV1) MarshalJSON() ([]byte, error) {
	return json.Marshal([2]any{p.Name, p.MaxSDKVersion})
}

// UnmarshalJSON decodes the [name, maxSdkVersion] pair.
func (p *permissionV1) UnmarshalJSON(data []byte) error {
	var raw [2]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	if err := json.Unmarshal(raw[0], &p.Name); err != nil {
		return err
	}

	p.MaxSDKVersion = nil
	if len(raw[1]) > 0 && string(raw[1]) != "null" {
		var n int
		if err := json.Unmarshal(raw[1], &n); err != nil {
			return err
		}

		p.MaxSDKVersion = &n
	}

	return nil
}

type repoV1 struct {
	Timestamp   int64  `json:"timestamp"`
	Version     int    `json:"version"`
	Name        string `json:"name"`
	Icon        string `json:"icon"`
	Address     string `json:"address"`
	Description string `json:"description"`
}

type requestsV1 struct {
	Install   []string `json:"install"`
	Uninstall []string `json:"uninstall"`
}

type appV1 struct {
	PackageName          string   `json:"packageName"`
	Name                 string   `json:"name,omitempty"`
	Summary              string   `json:"summary,omitempty"`
	Description          string   `json:"description,omitempty"`
	License              string   `json:"license"`
	SourceCode           string   `json:"sourceCode,omitempty"`
	IssueTracker         string   `json:"issueTracker,omitempty"`
	WebSite              string   `json:"webSite,omitempty"`
	Categories           []string `json:"categories,omitempty"`
	AuthorName           string   `json:"authorName,omitempty"`
	AuthorEmail          string   `json:"authorEmail,omitempty"`
	AuthorWebSite        string   `json:"authorWebSite,omitempty"`
	Donate               string   `json:"donate,omitempty"`
	Added                int64    `json:"added,omitempty"`
	LastUpdated          int64    `json:"lastUpdated,omitempty"`
	Icon                 string   `json:"icon,omitempty"`
	SuggestedVersionCode string   `json:"suggestedVersionCode,omitempty"`
	SuggestedVersionName string   `json:"suggestedVersionName,omitempty"`
}

type packageV1 struct {
	Added               int64          `json:"added,omitempty"`
	APKName             string         `json:"apkName"`
	Hash                string         `json:"hash"`
	HashType            string         `json:"hashType"`
	MinSDKVersion       int            `json:"minSdkVersion,omitempty"`
	TargetSDKVersion    int            `json:"targetSdkVersion,omitempty"`
	PackageName         string         `json:"packageName"`
	Signer              string         `json:"signer,omitempty"`
	Size                int64          `json:"size"`
	UsesPermission      []permissionV1 `json:"uses-permission,omitempty"`
	UsesPermissionSDK23 []permissionV1 `json:"uses-permission-sdk-23,omitempty"`
	VersionCode         int64          `json:"versionCode"`
	VersionName         string         `json:"versionName"`
	NativeCode          []string       `json:"nativecode,omitempty"`
	Features            []string       `json:"features,omitempty"`
}

type indexV1 struct {
	Repo     repoV1                 `json:"repo"`
	Requests requestsV1             `json:"requests"`
	Apps     []appV1                `json:"apps"`
	Packages map[string][]packageV1 `json:"packages"`
}

func localized(s string) map[string]string {
	return map[string]string{defaultLocale: s}
}

// newVersionV2 converts the inspected APK into an index-v2 version entry.
func newVersionV2(info APKInfo, apkName string, added int64) versionV2 {
	signer := signerV2{SHA256: append([]string(nil), info.Signers...)}
	if len(info.Signers) > 1 {
		signer.HasMultipleSigners = true
	}

	manifest := manifestV2{
		VersionName: info.VersionName,
		VersionCode: info.VersionCode,
		UsesSdk: &usesSdkV2{
			MinSDKVersion:    info.MinSDKVersion,
			TargetSDKVersion: info.TargetSDKVersion,
		},
		Signer:     &signer,
		NativeCode: append([]string(nil), info.NativeCode...),
	}

	for _, p := range info.Permissions {
		manifest.UsesPermission = append(manifest.UsesPermission, permissionV2{Name: p.Name, MaxSDKVersion: p.MaxSDKVersion})
	}

	for _, p := range info.PermissionsSDK23 {
		manifest.UsesPermissionSDK23 = append(manifest.UsesPermissionSDK23, permissionV2{Name: p.Name, MaxSDKVersion: p.MaxSDKVersion})
	}

	for _, f := range info.Features {
		manifest.Features = append(manifest.Features, featureV2{Name: f})
	}

	return versionV2{
		Added:    added,
		File:     fileRef{Name: "/" + apkName, SHA256: info.SHA256, Size: info.Size},
		Manifest: manifest,
	}
}

// buildIndexV2 assembles the complete index-v2 document for the single app in
// the repository.
func buildIndexV2(m Metadata, address, pkg, iconName string, iconSHA string, iconSize, added, lastUpdated int64, versions map[string]versionV2) indexV2 {
	icon := map[string]fileRef{
		defaultLocale: {Name: "/icons/" + iconName, SHA256: iconSHA, Size: iconSize},
	}

	meta := metadataV2{
		Name:          localized(m.Name),
		Summary:       localized(m.Summary),
		Description:   localized(m.Description),
		Added:         added,
		LastUpdated:   lastUpdated,
		WebSite:       m.WebSite,
		License:       m.License,
		SourceCode:    m.SourceCode,
		IssueTracker:  m.IssueTracker,
		Categories:    append([]string(nil), m.Categories...),
		AuthorName:    m.AuthorName,
		AuthorEmail:   m.AuthorEmail,
		AuthorWebSite: m.AuthorWebSite,
		Icon:          icon,
	}

	if m.Donate != "" {
		meta.Donate = []string{m.Donate}
	}

	// The preferred signer is the signer of the newest version.
	var newest versionV2
	newestFound := false

	for _, v := range versions {
		if !newestFound || v.Manifest.VersionCode > newest.Manifest.VersionCode {
			newest = v
			newestFound = true
		}
	}

	if newest.Manifest.Signer != nil && len(newest.Manifest.Signer.SHA256) > 0 {
		meta.PreferredSigner = newest.Manifest.Signer.SHA256[0]
	}

	return indexV2{
		Repo: repoV2{
			Name:        localized(m.RepoName),
			Description: localized(m.RepoDescription),
			Icon:        icon,
			Address:     address,
			Timestamp:   lastUpdated,
		},
		Packages: map[string]packageV2{
			pkg: {
				Metadata: meta,
				Versions: versions,
			},
		},
	}
}

// buildIndexV1 derives the legacy index-v1 document from the same data.
func buildIndexV1(m Metadata, address, pkg, iconName string, added, lastUpdated int64, versions map[string]versionV2) indexV1 {
	sorted := sortedVersions(versions)
	newest := sorted[0]

	pkgs := make([]packageV1, 0, len(sorted))

	for _, v := range sorted {
		p := packageV1{
			Added:       v.Added,
			APKName:     baseName(v.File.Name),
			Hash:        v.File.SHA256,
			HashType:    "sha256",
			PackageName: pkg,
			Size:        v.File.Size,
			VersionCode: v.Manifest.VersionCode,
			VersionName: v.Manifest.VersionName,
			NativeCode:  append([]string(nil), v.Manifest.NativeCode...),
		}

		if v.Manifest.UsesSdk != nil {
			p.MinSDKVersion = v.Manifest.UsesSdk.MinSDKVersion
			p.TargetSDKVersion = v.Manifest.UsesSdk.TargetSDKVersion
		}

		if v.Manifest.Signer != nil && len(v.Manifest.Signer.SHA256) > 0 {
			p.Signer = v.Manifest.Signer.SHA256[0]
		}

		for _, perm := range v.Manifest.UsesPermission {
			p.UsesPermission = append(p.UsesPermission, permissionV1{Name: perm.Name, MaxSDKVersion: perm.MaxSDKVersion})
		}

		for _, perm := range v.Manifest.UsesPermissionSDK23 {
			p.UsesPermissionSDK23 = append(p.UsesPermissionSDK23, permissionV1{Name: perm.Name, MaxSDKVersion: perm.MaxSDKVersion})
		}

		for _, f := range v.Manifest.Features {
			p.Features = append(p.Features, f.Name)
		}

		pkgs = append(pkgs, p)
	}

	return indexV1{
		Repo: repoV1{
			Timestamp:   lastUpdated,
			Version:     metadataVersion,
			Name:        m.RepoName,
			Icon:        iconName,
			Address:     address,
			Description: m.RepoDescription,
		},
		Requests: requestsV1{Install: []string{}, Uninstall: []string{}},
		Apps: []appV1{{
			PackageName:          pkg,
			Name:                 m.Name,
			Summary:              m.Summary,
			Description:          m.Description,
			License:              m.License,
			SourceCode:           m.SourceCode,
			IssueTracker:         m.IssueTracker,
			WebSite:              m.WebSite,
			Categories:           append([]string(nil), m.Categories...),
			AuthorName:           m.AuthorName,
			AuthorEmail:          m.AuthorEmail,
			AuthorWebSite:        m.AuthorWebSite,
			Donate:               m.Donate,
			Added:                added,
			LastUpdated:          lastUpdated,
			Icon:                 iconName,
			SuggestedVersionCode: strconv.FormatInt(newest.Manifest.VersionCode, 10),
			SuggestedVersionName: newest.Manifest.VersionName,
		}},
		Packages: map[string][]packageV1{pkg: pkgs},
	}
}

// sortedVersions returns the versions sorted by versionCode descending (then
// by APK SHA-256 for a stable order).
func sortedVersions(versions map[string]versionV2) []versionV2 {
	out := make([]versionV2, 0, len(versions))
	for _, v := range versions {
		out = append(out, v)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Manifest.VersionCode != out[j].Manifest.VersionCode {
			return out[i].Manifest.VersionCode > out[j].Manifest.VersionCode
		}

		return out[i].File.SHA256 < out[j].File.SHA256
	})

	return out
}

// baseName returns the last element of a slash-separated index file name.
func baseName(name string) string {
	name = strings.TrimLeft(name, "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		return name[i+1:]
	}

	return name
}
