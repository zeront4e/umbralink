package server

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"strings"
	"testing"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
)

// pngTestHeader builds a PNG signature + IHDR chunk (enough for
// image.DecodeConfig) with the given dimensions.
func pngTestHeader(w, h uint32) []byte {
	var buf bytes.Buffer

	buf.WriteString("\x89PNG\r\n\x1a\n")

	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], w)
	binary.BigEndian.PutUint32(ihdr[4:8], h)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // colour type: RGBA

	var length [4]byte
	binary.BigEndian.PutUint32(length[:], 13)

	buf.Write(length[:])
	buf.WriteString("IHDR")
	buf.Write(ihdr)

	var sum [4]byte
	binary.BigEndian.PutUint32(sum[:], crc32.ChecksumIEEE(append([]byte("IHDR"), ihdr...)))

	buf.Write(sum[:])

	return buf.Bytes()
}

func TestValidateAnnounceAcceptsValid(t *testing.T) {
	services := []protocol.Service{
		{Name: "web", Description: "a site", Ports: []protocol.ServicePort{{Port: 80, Protocol: "tcp"}}},
		{Name: "dns", Ports: []protocol.ServicePort{{Port: 53, Protocol: "udp"}, {Port: 53, Protocol: "tcp"}}},
	}

	if err := validateAnnounce("alice", services); err != nil {
		t.Fatalf("validateAnnounce rejected a valid announcement: %v", err)
	}
}

func TestValidateAnnounceRejectsOversize(t *testing.T) {
	valid := protocol.Service{Name: "web", Ports: []protocol.ServicePort{{Port: 80, Protocol: "tcp"}}}

	// Too many services.
	many := make([]protocol.Service, maxAnnouncedServices+1)

	for i := range many {
		many[i] = protocol.Service{Name: "svc", Ports: valid.Ports}
	}

	if err := validateAnnounce("alice", many); err == nil || !strings.Contains(err.Error(), "too many services") {
		t.Fatalf("too many services: err = %v", err)
	}

	// Too many ports per service.
	ports := make([]protocol.ServicePort, maxAnnouncedPorts+1)

	for i := range ports {
		ports[i] = protocol.ServicePort{Port: i + 1, Protocol: "tcp"}
	}

	svc := valid
	svc.Ports = ports

	if err := validateAnnounce("alice", []protocol.Service{svc}); err == nil || !strings.Contains(err.Error(), "too many ports") {
		t.Fatalf("too many ports: err = %v", err)
	}

	// Oversize description and icon.
	svc = valid

	svc.Description = strings.Repeat("x", maxAnnouncedDescription+1)

	if err := validateAnnounce("alice", []protocol.Service{svc}); err == nil || !strings.Contains(err.Error(), "description too long") {
		t.Fatalf("long description: err = %v", err)
	}

	svc = valid

	svc.Icon = strings.Repeat("x", maxAnnouncedIconBytes+1)

	if err := validateAnnounce("alice", []protocol.Service{svc}); err == nil || !strings.Contains(err.Error(), "icon too large") {
		t.Fatalf("large icon: err = %v", err)
	}
}

// TestValidateAnnounceRejectsIconBombs covers the decompression-bomb guard: a
// tiny compressed PNG that declares huge dimensions is refused, so the server
// never forwards it to every client's image decoder.
func TestValidateAnnounceRejectsIconBombs(t *testing.T) {
	svc := protocol.Service{Name: "web", Ports: []protocol.ServicePort{{Port: 80, Protocol: "tcp"}}}

	svc.Icon = base64.StdEncoding.EncodeToString(pngTestHeader(5000, 5000))

	if err := validateAnnounce("alice", []protocol.Service{svc}); err == nil || !strings.Contains(err.Error(), "icon") {
		t.Fatalf("icon bomb: err = %v, want icon error", err)
	}

	// A small icon is accepted.
	svc.Icon = base64.StdEncoding.EncodeToString(pngTestHeader(16, 16))

	if err := validateAnnounce("alice", []protocol.Service{svc}); err != nil {
		t.Fatalf("small icon rejected: %v", err)
	}
}

// TestValidateAnnounceRejectsTotalIconBytes bounds all icons of one
// announcement together. Each icon stays under the per-icon cap but the sum
// exceeds the announcement budget.
func TestValidateAnnounceRejectsTotalIconBytes(t *testing.T) {
	// ~1.2 MiB base64 per icon (under the 1.5 MiB per-icon cap); DecodeConfig
	// stops after IHDR, so trailing bytes pad the payload while keeping the
	// header valid. Six of them exceed the 6 MiB announcement budget.
	pad := bytes.Repeat([]byte{0}, 900<<10)
	icon := base64.StdEncoding.EncodeToString(append(pngTestHeader(8, 8), pad...))

	var services []protocol.Service

	for i := 0; i < 6; i++ {
		services = append(services, protocol.Service{
			Name:  fmt.Sprintf("svc-%d", i),
			Icon:  icon,
			Ports: []protocol.ServicePort{{Port: 80, Protocol: "tcp"}},
		})
	}

	if err := validateAnnounce("alice", services); err == nil || !strings.Contains(err.Error(), "announced icons too large") {
		t.Fatalf("total icon bytes: err = %v, want total cap error", err)
	}
}

func TestValidateAnnounceRejectsBadFields(t *testing.T) {
	// Fresh per subtest: the Ports slice would otherwise be shared.
	base := func() protocol.Service {
		return protocol.Service{Name: "web", Ports: []protocol.ServicePort{{Port: 80, Protocol: "tcp"}}}
	}

	cases := []struct {
		name   string
		mutate func(*protocol.Service)
		want   string
	}{
		{"bad name", func(s *protocol.Service) { s.Name = "Web Site" }, ""},
		{"duplicate", func(s *protocol.Service) { s.Name = "web" }, "duplicate"},
		{"port zero", func(s *protocol.Service) { s.Ports[0].Port = 0 }, "invalid port"},
		{"port too large", func(s *protocol.Service) { s.Ports[0].Port = 70000 }, "invalid port"},
		{"bad protocol", func(s *protocol.Service) { s.Ports[0].Protocol = "sctp" }, "invalid protocol"},
		{"duplicate port", func(s *protocol.Service) {
			s.Ports = append(s.Ports, protocol.ServicePort{Port: 80, Protocol: "TCP"})
		}, "duplicate port"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Duplicate names only make sense with two entries.
			services := []protocol.Service{base()}

			if tc.name == "duplicate" {
				services = append(services, base())
			}

			tc.mutate(&services[len(services)-1])

			err := validateAnnounce("alice", services)

			if err == nil {
				t.Fatalf("validateAnnounce accepted %s", tc.name)
			}

			if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validateAnnounce(%s) = %q, want %q in error", tc.name, err, tc.want)
			}
		})
	}
}

func TestServicesForAnnouncedInheritsConfiguredMetadata(t *testing.T) {
	cfg := config.NewDefault()
	cfg.Services = []config.ServiceConfig{{
		Name:        "basalt",
		Description: "server description",
		Icon:        "server-icon",
		HTTP:        true,
		Owner:       "alice",
		Ports:       []config.ServicePortConfig{{Port: 4201, Protocol: "tcp"}},
		Access:      config.Access{All: true},
	}}

	announced := []protocol.Service{{
		Name:  "basalt",
		Ports: []protocol.ServicePort{{Port: 4201, Protocol: "tcp"}},
	}}

	svcs := servicesFor("alice", cfg, announced)

	if len(svcs) != 1 {
		t.Fatalf("services = %+v", svcs)
	}

	got := svcs[0]

	if got.Icon != "server-icon" || got.Description != "server description" {
		t.Fatalf("announced service wiped configured metadata: %+v", got)
	}

	// A non-empty announced icon still overrides the configured one.
	announced[0].Icon = "client-icon"
	svcs = servicesFor("alice", cfg, announced)

	if svcs[0].Icon != "client-icon" {
		t.Fatalf("announced icon did not override: %+v", svcs[0])
	}

	// Configured ports are authoritative: an announcement must not add or
	// change the ports of a configured service.
	announced[0].Ports = []protocol.ServicePort{{Port: 4202, Protocol: "tcp"}}
	svcs = servicesFor("alice", cfg, announced)

	if len(svcs[0].Ports) != 1 || svcs[0].Ports[0].Port != 4201 {
		t.Fatalf("announced ports overrode configured ports: %+v", svcs[0].Ports)
	}
}
