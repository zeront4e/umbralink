package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/zeront4e/umbralink/internal/config"
)

// configJSON is the structured (JSON) view of configuration.yml used by the
// form-based web UI editor. Durations are human-friendly strings ("90d"),
// timestamps are RFC 3339, and access is split into access-all/access-clients
// so a browser form can edit everything without touching YAML.
type configJSON struct {
	Server   serverJSON    `json:"server"`
	Clients  []clientJSON  `json:"clients"`
	Services []serviceJSON `json:"services"`
}

type serverJSON struct {
	Name                 string  `json:"name"`
	Listen               string  `json:"listen"`
	Subnet               string  `json:"subnet"`
	LocalIP              string  `json:"local-ip"`
	KeyExpiry            string  `json:"key-expiry"`
	AuthTimeout          string  `json:"auth-timeout"`
	ServiceProbeInterval string  `json:"service-probe-interval"`
	JoinPath             string  `json:"join-path"`
	JoinRequestExpiry    string  `json:"join-request-expiry"`
	MaxSessions          int     `json:"max-sessions"`
	MaxSessionsPerIP     int     `json:"max-sessions-per-ip"`
	TLS                  tlsJSON `json:"tls"`
}

type tlsJSON struct {
	SelfSigned   bool     `json:"self-signed"`
	Cert         string   `json:"cert"`
	Key          string   `json:"key"`
	Validity     string   `json:"validity"`
	DNSNames     []string `json:"dns-names"`
	IPAddresses  []string `json:"ip-addresses"`
	AcmeDomain   string   `json:"acme-domain"`
	AcmeEmail    string   `json:"acme-email"`
	AcmeHTTPPort int      `json:"acme-http-port"`
}

type clientJSON struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	LocalIP     string `json:"local-ip"`
	PublicKey   string `json:"public-key"`
	CreatedAt   string `json:"created-at"`
}

type serviceJSON struct {
	Name            string     `json:"name"`
	Description     string     `json:"description"`
	Icon            string     `json:"icon"`
	Sound           string     `json:"sound"`
	NotificationURL string     `json:"notification-url"`
	HTTP            bool       `json:"http"`
	Owner           string     `json:"owner"`
	Ports           []portJSON `json:"ports"`
	AccessAll       bool       `json:"access-all"`
	AccessClients   []string   `json:"access-clients"`
	ListenAddress   string     `json:"listen-address"`
}

type portJSON struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
}

// handleWebUIStructuredConfig serves (GET) the active configuration as
// structured JSON, or replaces it (POST) from a structured JSON document.
// Like the raw YAML editor, POST validates before writing, so an invalid
// submission never touches the file. The response reports which changes
// require a server restart (listen/TLS) to take effect.
func (s *Server) handleWebUIStructuredConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.getWebUIStructuredConfig(w)
	case http.MethodPost:
		s.postWebUIStructuredConfig(w, r)
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) getWebUIStructuredConfig(w http.ResponseWriter) {
	f, rev, err := s.readConfigForEdit()

	if err != nil {
		writeWebuiError(w, http.StatusNotFound, err.Error())
		return
	}

	writeWebuiJSON(w, map[string]any{
		"config":   toConfigJSON(f),
		"revision": rev,
		"path":     s.opts.ConfigPath,
	})
}

func (s *Server) postWebUIStructuredConfig(w http.ResponseWriter, r *http.Request) {
	if s.opts.ConfigPath == "" {
		writeWebuiError(w, http.StatusInternalServerError, "server has no configuration file path")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))

	if err != nil {
		writeWebuiError(w, http.StatusBadRequest, "reading request: "+err.Error())
		return
	}

	var req struct {
		Revision string     `json:"revision"`
		Config   configJSON `json:"config"`
	}

	if err := json.Unmarshal(body, &req); err != nil {
		writeWebuiError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	// The revision is mandatory: without it the optimistic-concurrency
	// check has nothing to compare against, so a save that skips the load
	// (e.g. a direct API client) would bypass the stale-document guard
	// entirely.
	if req.Revision == "" {
		writeWebuiError(w, http.StatusBadRequest, "missing revision: load the configuration before saving")
		return
	}

	// Serialize revision read → write → reload with the other
	// configuration writers (raw YAML save, join approval, join-path
	// regeneration): without this, a writer in flight could slip between
	// the revision read and the rename and its change would be clobbered.
	configWriteMu.Lock()

	defer configWriteMu.Unlock()

	// Optimistic concurrency: reject a save built on a stale document so a
	// concurrent join approval or manual edit is never silently overwritten.
	_, rev, err := s.readConfigForEdit()

	if err != nil {
		writeWebuiError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if req.Revision != rev {
		writeWebuiError(w, http.StatusConflict,
			"configuration changed on disk since it was loaded. Reload and try again")
		return
	}

	next, err := fromConfigJSON(req.Config)

	if err != nil {
		writeWebuiError(w, http.StatusUnprocessableEntity, "configuration invalid: "+err.Error())
		return
	}

	oldCfg, _, err := s.readConfigForEdit()

	if err != nil {
		writeWebuiError(w, http.StatusInternalServerError, err.Error())
		return
	}

	stampClientCreatedAt(oldCfg, next)

	if err := next.Validate(); err != nil {
		writeWebuiError(w, http.StatusUnprocessableEntity, "configuration invalid: "+err.Error())
		return
	}

	out, err := next.Marshal()

	if err != nil {
		writeWebuiError(w, http.StatusInternalServerError, "encoding configuration: "+err.Error())
		return
	}

	old := s.snapshot()

	if err := saveConfigAtomic(s.opts.ConfigPath, out); err != nil {
		writeWebuiError(w, http.StatusInternalServerError, "writing configuration file: "+err.Error())
		return
	}

	s.reloadLocked()

	s.log.Printf("web UI: configuration updated via structured editor (%d clients, %d services)",
		len(next.Clients), len(next.Services))

	fields := restartFields(old, next)

	writeWebuiJSON(w, map[string]any{
		"ok":               true,
		"revision":         revisionOf(out),
		"restart-required": len(fields) > 0,
		"restart-fields":   fields,
	})
}

// handleWebUIJoinRegenerate replaces the join-path token with a fresh random
// one (the equivalent of `server init`'s token generation) and returns the
// new join endpoint.
func (s *Server) handleWebUIJoinRegenerate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if s.opts.ConfigPath == "" {
		writeWebuiError(w, http.StatusInternalServerError, "server has no configuration file path")
		return
	}

	token, err := config.NewJoinToken()

	if err != nil {
		writeWebuiError(w, http.StatusInternalServerError, "generating join token: "+err.Error())
		return
	}

	// Serialize snapshot → write → reload with the other configuration
	// writers: a structured save built on the same snapshot must not land
	// between this read and this rename, or the fresh token (or the other
	// writer's change) would be lost.
	configWriteMu.Lock()

	defer configWriteMu.Unlock()

	cur, _, err := s.readConfigForEdit()

	if err != nil {
		writeWebuiError(w, http.StatusInternalServerError, err.Error())
		return
	}

	next := *cur
	next.Server.JoinPath = token

	if err := next.Validate(); err != nil {
		writeWebuiError(w, http.StatusUnprocessableEntity, "configuration invalid: "+err.Error())
		return
	}

	out, err := next.Marshal()

	if err != nil {
		writeWebuiError(w, http.StatusInternalServerError, "encoding configuration: "+err.Error())
		return
	}

	if err := saveConfigAtomic(s.opts.ConfigPath, out); err != nil {
		writeWebuiError(w, http.StatusInternalServerError, "writing configuration file: "+err.Error())
		return
	}

	s.reloadLocked()
	s.log.Printf("web UI: regenerated join-path token")

	writeWebuiJSON(w, map[string]any{
		"ok":            true,
		"join-path":     token,
		"join-endpoint": s.JoinEndpoint(),
		"revision":      revisionOf(out),
	})
}

// handleWebUIValidateConfig validates a structured config document without
// saving it, so the form can show errors as the user types. It always answers
// 200 with {"valid": bool, "error": string}.
func (s *Server) handleWebUIValidateConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))

	if err != nil {
		writeWebuiError(w, http.StatusBadRequest, "reading request: "+err.Error())
		return
	}

	var req struct {
		Config configJSON `json:"config"`
	}

	if err := json.Unmarshal(body, &req); err != nil {
		writeWebuiJSON(w, map[string]any{"valid": false, "error": "invalid request body: " + err.Error()})
		return
	}

	next, err := fromConfigJSON(req.Config)

	if err != nil {
		writeWebuiJSON(w, map[string]any{"valid": false, "error": err.Error()})
		return
	}

	if err := next.Validate(); err != nil {
		writeWebuiJSON(w, map[string]any{"valid": false, "error": err.Error()})
		return
	}

	writeWebuiJSON(w, map[string]any{"valid": true})
}

// readConfigForEdit reads and parses the on-disk config and returns it with a
// content hash used as the optimistic-concurrency revision.
func (s *Server) readConfigForEdit() (*config.File, string, error) {
	if s.opts.ConfigPath == "" {
		return nil, "", errors.New("server has no configuration file path")
	}

	data, err := os.ReadFile(s.opts.ConfigPath)

	if err != nil {
		return nil, "", errors.New("cannot read configuration file: " + err.Error())
	}

	f, err := config.Load(data)

	if err != nil {
		return nil, "", err
	}

	return f, revisionOf(data), nil
}

func revisionOf(data []byte) string {
	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:])
}

// restartFields returns the config areas that only take effect after a
// process restart (the TLS/QUIC stack and listen address are built once in
// Start. A runtime reload cannot rebind them).
func restartFields(old, next *config.File) []string {
	var out []string

	if old.Server.EffectiveListen() != next.Server.EffectiveListen() {
		out = append(out, "server.listen")
	}

	if !reflect.DeepEqual(old.Server.TLS, next.Server.TLS) {
		out = append(out, "server.tls")
	}

	return out
}

// toConfigJSON converts a parsed config into its structured JSON form.
func toConfigJSON(f *config.File) configJSON {
	out := configJSON{
		Clients:  []clientJSON{},
		Services: []serviceJSON{},
	}

	out.Server = serverJSON{
		Name:                 f.Server.Name,
		Listen:               f.Server.Listen,
		Subnet:               f.Server.Subnet,
		LocalIP:              f.Server.LocalIP,
		KeyExpiry:            durStr(f.Server.KeyExpiry),
		AuthTimeout:          durStr(f.Server.AuthTimeout),
		ServiceProbeInterval: durStr(f.Server.ServiceProbeInterval),
		JoinPath:             f.Server.JoinPath,
		JoinRequestExpiry:    durStr(f.Server.JoinRequestExpiry),
		MaxSessions:          f.Server.MaxSessions,
		MaxSessionsPerIP:     f.Server.MaxSessionsPerIP,
		TLS: tlsJSON{
			SelfSigned:   f.Server.TLS.SelfSigned,
			Cert:         f.Server.TLS.Cert,
			Key:          f.Server.TLS.Key,
			Validity:     durStr(f.Server.TLS.Validity),
			DNSNames:     nonNil(f.Server.TLS.DNSNames),
			IPAddresses:  nonNil(f.Server.TLS.IPAddresses),
			AcmeDomain:   f.Server.TLS.AcmeDomain,
			AcmeEmail:    f.Server.TLS.AcmeEmail,
			AcmeHTTPPort: f.Server.TLS.AcmeHTTPPort,
		},
	}

	for _, c := range f.Clients {
		out.Clients = append(out.Clients, clientJSON{
			Name:        c.Name,
			Description: c.Description,
			LocalIP:     c.LocalIP,
			PublicKey:   c.PublicKey,
			CreatedAt:   timeStr(c.CreatedAt),
		})
	}

	for _, s := range f.Services {
		svc := serviceJSON{
			Name:            s.Name,
			Description:     s.Description,
			Icon:            s.Icon,
			Sound:           s.Sound,
			NotificationURL: s.NotificationURL,
			HTTP:            s.HTTP,
			Owner:           s.Owner,
			Ports:           []portJSON{},
			AccessAll:       s.Access.All,
			AccessClients:   nonNil(s.Access.Clients),
			ListenAddress:   s.ListenAddress,
		}
		for _, p := range s.Ports {
			svc.Ports = append(svc.Ports, portJSON{Port: p.Port, Protocol: p.Protocol})
		}
		out.Services = append(out.Services, svc)
	}

	return out
}

// fromConfigJSON converts the structured JSON form into a config.File. It
// only decodes. Callers must still Validate before saving.
func fromConfigJSON(j configJSON) (*config.File, error) {
	f := &config.File{}
	f.Server.Name = strings.TrimSpace(j.Server.Name)
	f.Server.Listen = strings.TrimSpace(j.Server.Listen)
	f.Server.Subnet = strings.TrimSpace(j.Server.Subnet)
	f.Server.LocalIP = strings.TrimSpace(j.Server.LocalIP)
	f.Server.JoinPath = strings.TrimSpace(j.Server.JoinPath)

	var err error

	if f.Server.KeyExpiry, err = parseDur(j.Server.KeyExpiry); err != nil {
		return nil, fmt.Errorf("server.key-expiry: %w", err)
	}

	if f.Server.AuthTimeout, err = parseDur(j.Server.AuthTimeout); err != nil {
		return nil, fmt.Errorf("server.auth-timeout: %w", err)
	}

	if f.Server.ServiceProbeInterval, err = parseDur(j.Server.ServiceProbeInterval); err != nil {
		return nil, fmt.Errorf("server.service-probe-interval: %w", err)
	}

	if f.Server.JoinRequestExpiry, err = parseDur(j.Server.JoinRequestExpiry); err != nil {
		return nil, fmt.Errorf("server.join-request-expiry: %w", err)
	}

	f.Server.MaxSessions = j.Server.MaxSessions
	f.Server.MaxSessionsPerIP = j.Server.MaxSessionsPerIP

	t := &f.Server.TLS
	t.SelfSigned = j.Server.TLS.SelfSigned
	t.Cert = strings.TrimSpace(j.Server.TLS.Cert)
	t.Key = strings.TrimSpace(j.Server.TLS.Key)
	t.AcmeDomain = strings.TrimSpace(j.Server.TLS.AcmeDomain)
	t.AcmeEmail = strings.TrimSpace(j.Server.TLS.AcmeEmail)
	t.AcmeHTTPPort = j.Server.TLS.AcmeHTTPPort
	t.DNSNames = cleanList(j.Server.TLS.DNSNames)
	t.IPAddresses = cleanList(j.Server.TLS.IPAddresses)

	if t.Validity, err = parseDur(j.Server.TLS.Validity); err != nil {
		return nil, fmt.Errorf("server.tls.validity: %w", err)
	}

	for _, c := range j.Clients {
		cc := config.ClientConfig{
			Name:        strings.TrimSpace(c.Name),
			Description: c.Description,
			LocalIP:     strings.TrimSpace(c.LocalIP),
			PublicKey:   strings.TrimSpace(c.PublicKey),
		}

		if cc.CreatedAt, err = parseTime(c.CreatedAt); err != nil {
			return nil, fmt.Errorf("client %q: created-at: %w", c.Name, err)
		}

		f.Clients = append(f.Clients, cc)
	}

	for _, sv := range j.Services {
		sc := config.ServiceConfig{
			Name:            strings.TrimSpace(sv.Name),
			Description:     sv.Description,
			Icon:            strings.TrimSpace(sv.Icon),
			Sound:           strings.TrimSpace(sv.Sound),
			NotificationURL: strings.TrimSpace(sv.NotificationURL),
			HTTP:            sv.HTTP,
			Owner:           strings.TrimSpace(sv.Owner),
			ListenAddress:   strings.TrimSpace(sv.ListenAddress),
		}

		if sv.AccessAll {
			sc.Access = config.Access{All: true}
		} else {
			clients := cleanList(sv.AccessClients)

			if len(clients) == 0 {
				return nil, fmt.Errorf("service %q: select at least one client, or choose \"all\"", sv.Name)
			}

			sc.Access = config.Access{Clients: clients}
		}

		for _, p := range sv.Ports {
			sc.Ports = append(sc.Ports, config.ServicePortConfig{
				Port:     p.Port,
				Protocol: strings.ToLower(strings.TrimSpace(p.Protocol)),
			})
		}

		f.Services = append(f.Services, sc)
	}

	return f, nil
}

// stampClientCreatedAt preserves the server-recorded registration time for
// clients that already existed and stamps the current time for new clients
// whose created-at was left empty. A zero created-at would make key expiry
// fall back to the client-claimed timestamp.
func stampClientCreatedAt(old, next *config.File) {
	now := time.Now()

	for i := range next.Clients {
		c := &next.Clients[i]

		if old != nil {
			if prev := old.ClientByName(c.Name); prev != nil && !prev.CreatedAt.IsZero() {
				c.CreatedAt = prev.CreatedAt
				continue
			}
		}

		if c.CreatedAt.IsZero() {
			c.CreatedAt = now
		}
	}
}

func durStr(d config.Duration) string {
	if d.Std() <= 0 {
		return ""
	}

	return d.String()
}

func timeStr(t time.Time) string {
	if t.IsZero() {
		return ""
	}

	return t.Format(time.RFC3339)
}

func parseDur(s string) (config.Duration, error) {
	s = strings.TrimSpace(s)

	if s == "" {
		return 0, nil
	}

	d, err := config.ParseDuration(s)

	if err != nil {
		return 0, err
	}

	return config.Duration(d), nil
}

func parseTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)

	if s == "" {
		return time.Time{}, nil
	}

	return time.Parse(time.RFC3339, s)
}

func cleanList(in []string) []string {
	var out []string

	for _, v := range in {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}

	return out
}

func nonNil(in []string) []string {
	if in == nil {
		return []string{}
	}

	return in
}
