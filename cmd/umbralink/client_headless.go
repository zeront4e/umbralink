package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/notify"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
	"github.com/zeront4e/umbralink/internal/servicenotify"
)

// runHeadlessClient is the console client: it connects, binds the local
// 127.0.0.x listeners for all permitted services, announces its own
// services, and runs until the session closes or it is interrupted. It is
// selected with "umbralink client -headless" (or is the only mode in
// -tags nogui builds).
func runHeadlessClient(f clientFlags) {
	err := launchClient(f)

	if err != nil {
		if errors.Is(err, client.ErrAwaitingApproval) {
			keyid, _ := client.AwaitingKeyID(err)
			fmt.Fprintf(os.Stderr, "error: %v\n\n", err)
			fmt.Println("Your key was recorded as a join request. The server admin must approve it")
			fmt.Println("before you can connect. Tell the admin your key-id:")
			fmt.Printf("  %s\n\n", keyid)
			fmt.Println("After approval, re-run this command to connect.")
			os.Exit(1)
		}

		fmt.Fprintf(os.Stderr, "error: %v\n", err)

		os.Exit(1)
	}
}

// launchClient runs a headless, console-based umbralink client: it connects,
// binds the local 127.0.0.x listeners for all permitted services, announces
// its own services, and runs until the session closes or it is interrupted.
func launchClient(f clientFlags) error {
	if f.host == "" {
		return fmt.Errorf("-host is required (server name or IP)")
	}

	id, err := loadIdentity(f)

	if err != nil {
		return err
	}

	tlsCfg, err := clientTLSConfig(f)

	if err != nil {
		return err
	}

	services, err := parseServiceSpecs(f.services)

	if err != nil {
		return err
	}

	var exitDur time.Duration

	if f.exitAfter != "" {
		d, err := time.ParseDuration(f.exitAfter)

		if err != nil {
			return fmt.Errorf("invalid -exit-after: %w", err)
		}

		if d > 0 {
			exitDur = d
		}
	}

	fmt.Printf("client %q (%s)\n", id.Name, security.PublicKeyFingerprint(id.PubKey))
	fmt.Printf("connecting to %s:%d ...\n", f.host, f.port)

	var trust *client.TrustStore

	if f.identityPath != "" {
		ts, err := client.NewTrustStore(filepath.Join(filepath.Dir(f.identityPath), "trust.json"))

		if err != nil {
			return fmt.Errorf("load trust store: %w", err)
		}

		trust = ts
	}

	notifyLogger := log.New(os.Stderr, "[umbralink-notify] ", log.LstdFlags)
	notifyOpts, notifySettings := headlessNotificationSettings(notifyLogger)
	notifyOpts.Logger = notifyLogger
	notifyManager := servicenotify.New(notify.New(notifyOpts), notifyLogger, notifySettings)

	var cl *client.Client

	cl = client.New(client.Options{
		Trust:           trust,
		Host:            f.host,
		Port:            f.port,
		Path:            f.path,
		Identity:        id,
		TLS:             tlsCfg,
		Services:        services,
		ServiceAddr:     f.serviceAddr,
		RequireVerified: f.requireVerified,
		Callbacks: client.Callbacks{
			OnStatus: func(st client.Status) {
				if st.Connected && st.RTT > 0 {
					fmt.Printf("[status] connected, rtt=%s\n", st.RTT.Round(time.Millisecond))
				}
			},
			OnTopology: func(top protocol.Topology) {
				printTopology(top, id.Name, cl)
			},
			OnServiceStatus: func(st protocol.ServiceStatus) {
				state := "unreachable"
				if st.Reachable {
					state = "reachable"
				}
				fmt.Printf("[service-status] %s/%s %s\n", st.Peer, st.Service, state)
			},
			OnServiceNotification: func(n protocol.ServiceNotification) {
				notifyManager.Handle(n)
			},
			OnClose: func(err error) {
				fmt.Printf("\n[session closed] %v\n", err)
			},
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)

	if err := cl.Connect(ctx); err != nil {
		cancel()
		return err
	}

	cancel()

	fmt.Println("connected and authenticated.")

	// Run until the session closes, we are interrupted, or the timer fires.
	ctx2, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	defer stop()

	var timerC <-chan time.Time

	if exitDur > 0 {
		timer := time.NewTimer(exitDur)
		defer timer.Stop()
		timerC = timer.C
	}

	select {
	case <-cl.Done():
	case <-ctx2.Done():
		fmt.Println("\ninterrupted; closing.")
	case <-timerC:
		fmt.Println("\nexit-after elapsed. Closing.")
	}

	cl.Close()

	// Report local listener bind errors.
	if errs := cl.BindErrors(); len(errs) > 0 {
		for k, e := range errs {
			fmt.Fprintf(os.Stderr, "[bind error] %s: %v\n", k, e)
		}
	}

	return nil
}

// headlessNotificationSettings loads the same settings.json preferences the
// GUI uses (rate limit, per-service mutes, local custom sounds) so a headless
// client sharing the data directory behaves consistently.
func headlessNotificationSettings(logger *log.Logger) (notify.Options, servicenotify.Settings) {
	settings := servicenotify.Settings{
		MaxPerWindow: servicenotify.DefaultMaxPerWindow,
		Window:       servicenotify.DefaultWindow,
	}

	dir, err := client.DataDir()

	if err != nil {
		return notify.Options{}, settings
	}

	store, err := client.NewSettingsStore(dir)

	if err != nil {
		return notify.Options{WorkDir: filepath.Join(dir, "notifications")}, settings
	}

	prefs, err := store.Load()

	if err != nil {
		logger.Printf("could not load settings for notifications (using defaults): %v", err)
		return notify.Options{WorkDir: filepath.Join(dir, "notifications")}, settings
	}

	maxCount, window := prefs.NotificationRateLimit()
	settings.MaxPerWindow = maxCount
	settings.Window = window
	settings.Muted = prefs.NotificationMutedServices

	if prefs.NotificationDefaultSound != "" {
		settings.DefaultSoundPath = filepath.Join(dir, "notification-sounds", prefs.NotificationDefaultSound)
	}

	if len(prefs.NotificationServiceSounds) > 0 {
		settings.ServiceSoundPaths = make(map[string]string, len(prefs.NotificationServiceSounds))

		for key, name := range prefs.NotificationServiceSounds {
			if name != "" {
				settings.ServiceSoundPaths[key] = filepath.Join(dir, "notification-sounds", name)
			}
		}
	}

	return notify.Options{WorkDir: filepath.Join(dir, "notifications")}, settings
}

// printTopology renders the topology for the console.
func printTopology(top protocol.Topology, self string, cl *client.Client) {
	fmt.Println("\n--- tunnels -------------------------------------------------")

	for _, peer := range top.Peers {
		marker := " "

		if peer.Online {
			marker = "*"
		}

		tag := ""

		if peer.IsServer {
			tag = " (server)"
		}

		if peer.ID == self {
			tag = " (you)"
		}

		fmt.Printf(" %s %s%s  local ip %s\n", marker, peer.ID, tag, peer.LocalIP)

		// Client-to-client traffic is end-to-end encrypted with the peer's
		// identity key. Show the fingerprint and whether the user has marked
		// it verified, so it can be compared out of band.
		if !peer.IsServer && peer.ID != self {
			if info, ok := cl.PeerInfoFor(peer.ID); ok {
				state := string(info.State)
				fp := info.Fingerprint

				if fp == "" {
					fp = "no identity key (end-to-end encryption unavailable)"
				}

				fmt.Printf("     identity: %s  %s\n", state, fp)
			}
		}

		for _, svc := range peer.Services {
			ports := make([]string, 0, len(svc.Ports))

			for _, p := range svc.Ports {
				ports = append(ports, fmt.Sprintf("%d/%s", p.Port, p.Protocol))
			}

			desc := ""

			if svc.Description != "" {
				desc = " - " + svc.Description
			}

			fmt.Printf("     - %s [%s]%s  -> connect via %s:<port>\n", svc.Name, strings.Join(ports, ", "), desc, peer.LocalIP)
		}
	}

	fmt.Println("-----------------------------------------------------------------")
}

// parseServiceSpecs parses "name:port/proto[,port/proto...]" entries.
func parseServiceSpecs(specs []string) ([]protocol.Service, error) {
	var out []protocol.Service

	for _, spec := range specs {
		name, rest, found := strings.Cut(spec, ":")

		if !found || name == "" {
			return nil, fmt.Errorf("invalid -service %q (want name:port/proto)", spec)
		}

		// The name is checked with the server's own rules: an invalid name
		// would otherwise surface only later (at announce, or not at all),
		// and the local error must point at the offending name.
		if err := config.ValidateName(name); err != nil {
			return nil, fmt.Errorf("invalid -service %q: %w", spec, err)
		}

		svc := protocol.Service{Name: name}

		for _, p := range splitAndTrim(rest) {
			portStr, proto, found := strings.Cut(p, "/")

			if !found {
				return nil, fmt.Errorf("invalid port spec %q (want port/proto)", p)
			}

			port, err := strconv.Atoi(portStr)

			if err != nil {
				return nil, fmt.Errorf("invalid port in %q: %w", p, err)
			}

			if port < 1 || port > 65535 {
				return nil, fmt.Errorf("invalid port %d in %q (want 1-65535)", port, p)
			}

			if proto != "tcp" && proto != "udp" {
				return nil, fmt.Errorf("protocol must be tcp or udp, got %q", proto)
			}

			svc.Ports = append(svc.Ports, protocol.ServicePort{Port: port, Protocol: proto})
		}

		if len(svc.Ports) == 0 {
			return nil, fmt.Errorf("service %q has no ports", name)
		}

		out = append(out, svc)
	}

	return out, nil
}
