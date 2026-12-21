package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// Metadata describes the app (and optionally the repository) in the index.
// It is stored as a JSON file and passed to "fdroidrepo add --metadata".
type Metadata struct {
	// PackageName is optional: when set it must match the APK's package name.
	// When empty the APK's package name is used.
	PackageName   string   `json:"packageName,omitempty"`
	Name          string   `json:"name"`
	Summary       string   `json:"summary"`
	Description   string   `json:"description"`
	License       string   `json:"license"`
	SourceCode    string   `json:"sourceCode,omitempty"`
	IssueTracker  string   `json:"issueTracker,omitempty"`
	WebSite       string   `json:"webSite,omitempty"`
	Categories    []string `json:"categories,omitempty"`
	AuthorName    string   `json:"authorName,omitempty"`
	AuthorEmail   string   `json:"authorEmail,omitempty"`
	AuthorWebSite string   `json:"authorWebSite,omitempty"`
	Donate        string   `json:"donate,omitempty"`
	// RepoName and RepoDescription are shown for the repository itself in the
	// F-Droid client. They default to Name and Summary.
	RepoName        string `json:"repoName,omitempty"`
	RepoDescription string `json:"repoDescription,omitempty"`
}

var packageNameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)

// LoadMetadata reads and validates a metadata JSON file. Unknown fields are
// rejected so a typo cannot silently drop a value.
func LoadMetadata(path string) (Metadata, error) {
	var m Metadata

	data, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, fmt.Errorf("%s: %w", path, err)
	}

	// Reject trailing garbage after the JSON document.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return m, fmt.Errorf("%s: unexpected data after the JSON object", path)
	}

	if err := m.Validate(); err != nil {
		return m, fmt.Errorf("%s: %w", path, err)
	}

	return m, nil
}

// Validate checks the required fields and normalizes optional ones.
func (m *Metadata) Validate() error {
	required := []struct {
		name  string
		value *string
	}{
		{"name", &m.Name},
		{"summary", &m.Summary},
		{"description", &m.Description},
		{"license", &m.License},
	}

	for _, r := range required {
		*r.value = strings.TrimSpace(*r.value)
		if *r.value == "" {
			return fmt.Errorf("missing required field %q", r.name)
		}
	}

	m.PackageName = strings.TrimSpace(m.PackageName)
	if m.PackageName != "" && !packageNameRe.MatchString(m.PackageName) {
		return fmt.Errorf("invalid packageName %q", m.PackageName)
	}

	for i, c := range m.Categories {
		m.Categories[i] = strings.TrimSpace(c)
	}

	m.RepoName = strings.TrimSpace(m.RepoName)
	if m.RepoName == "" {
		m.RepoName = m.Name
	}

	m.RepoDescription = strings.TrimSpace(m.RepoDescription)
	if m.RepoDescription == "" {
		m.RepoDescription = m.Summary
	}

	return nil
}
