// Package servicenotify turns received service notifications into local OS
// notifications: it applies per-service mute preferences, a sliding-window
// rate limit, local sound overrides and finally delegates to internal/notify.
package servicenotify

import (
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/notify"
	"github.com/zeront4e/umbralink/internal/protocol"
)

// Rate-limit defaults and bounds.
const (
	DefaultMaxPerWindow = 10
	MinMaxPerWindow     = 1
	MaxMaxPerWindow     = 1000
	DefaultWindow       = time.Minute
	MinWindowMinutes    = 1
	MaxWindowMinutes    = 1440
)

// ServiceKey returns the stable per-service settings key.
func ServiceKey(owner, service string) string {
	return owner + "/" + service
}

// Settings is the receiver-side configuration snapshot.
type Settings struct {
	MaxPerWindow      int
	Window            time.Duration
	Muted             map[string]bool
	DefaultSoundPath  string
	ServiceSoundPaths map[string]string
}

func cloneSettings(s Settings) Settings {
	out := s

	if s.Muted != nil {
		out.Muted = make(map[string]bool, len(s.Muted))
		for k, v := range s.Muted {
			out.Muted[k] = v
		}
	}

	if s.ServiceSoundPaths != nil {
		out.ServiceSoundPaths = make(map[string]string, len(s.ServiceSoundPaths))
		for k, v := range s.ServiceSoundPaths {
			out.ServiceSoundPaths[k] = v
		}
	}

	return out
}

// Shower is the notification delivery interface (satisfied by
// *notify.Notifier. Tests use a fake).
type Shower interface {
	Show(notify.Request) error
}

// Manager applies local preferences and rate limiting, then displays service
// notifications. It is safe for concurrent use.
type Manager struct {
	shower Shower
	logger *log.Logger

	mu       sync.Mutex
	settings Settings
	history  []time.Time
}

// New creates a Manager.
func New(shower Shower, logger *log.Logger, settings Settings) *Manager {
	if logger == nil {
		logger = log.Default()
	}

	return &Manager{
		shower:   shower,
		logger:   logger,
		settings: cloneSettings(settings),
	}
}

// Update replaces the receiver preferences (e.g. after a settings change).
func (m *Manager) Update(settings Settings) {
	m.mu.Lock()
	m.settings = cloneSettings(settings)
	m.mu.Unlock()
}

// Handle processes one incoming service notification. It is safe to call from
// the client's notification callback goroutine.
func (m *Manager) Handle(n protocol.ServiceNotification) {
	if m.shower == nil || strings.TrimSpace(n.Service) == "" {
		return
	}

	key := ServiceKey(n.Owner, n.Service)

	m.mu.Lock()

	settings := m.settings

	if settings.Muted[key] {
		m.mu.Unlock()
		return
	}

	max := settings.MaxPerWindow
	if max <= 0 {
		max = DefaultMaxPerWindow
	}

	max = min(max, MaxMaxPerWindow)

	window := settings.Window
	if window <= 0 {
		window = DefaultWindow
	}

	now := time.Now()
	cutoff := now.Add(-window)

	start := 0
	for start < len(m.history) && m.history[start].Before(cutoff) {
		start++
	}

	if start > 0 {
		m.history = append(m.history[:0], m.history[start:]...)
	}

	if len(m.history) >= max {
		m.mu.Unlock()
		m.logger.Printf("service notification from %s dropped: rate limit reached (%d per %s)",
			key, max, window)
		return
	}

	m.history = append(m.history, now)

	serviceSoundPath := settings.ServiceSoundPaths[key]
	defaultSoundPath := settings.DefaultSoundPath

	m.mu.Unlock()

	var iconPNG []byte

	if iconB64 := strings.TrimSpace(n.Icon); iconB64 != "" {
		data, err := base64.StdEncoding.DecodeString(iconB64)

		if err != nil {
			m.logger.Printf("service notification from %s: invalid icon encoding: %v", key, err)
		} else if vErr := notify.ValidateIconPNG(data); vErr == nil {
			iconPNG = data
		} else if small, downErr := config.DownscalePNG(data, notify.MaxIconBytes); downErr == nil &&
			notify.ValidateIconPNG(small) == nil {
			// Service icons can be larger than the OS notification icon
			// limit. Downscale a valid PNG rather than dropping the icon.
			iconPNG = small
		} else {
			m.logger.Printf("service notification from %s: ignoring invalid service icon: %v", key, vErr)
		}
	}

	// Sound precedence: local per-service override > local global custom
	// sound > service-provided sound (server UI) > OS default.
	var sound []byte

	if serviceSoundPath != "" {
		if data, err := loadNotificationSound(serviceSoundPath); err != nil {
			m.logger.Printf("service notification from %s: local service sound unavailable: %v", key, err)
		} else {
			sound = data
		}
	}

	if sound == nil && defaultSoundPath != "" {
		if data, err := loadNotificationSound(defaultSoundPath); err != nil {
			m.logger.Printf("service notification from %s: local default sound unavailable: %v", key, err)
		} else {
			sound = data
		}
	}

	if sound == nil {
		if soundB64 := strings.TrimSpace(n.Sound); soundB64 != "" {
			data, err := base64.StdEncoding.DecodeString(soundB64)

			if err != nil {
				m.logger.Printf("service notification from %s: invalid service sound encoding: %v", key, err)
			} else if _, err := notify.ValidateSound(data); err != nil {
				m.logger.Printf("service notification from %s: ignoring invalid service sound: %v", key, err)
			} else {
				sound = data
			}
		}
	}

	if err := m.shower.Show(notify.Request{
		Title:    n.Service,
		Message:  n.Message,
		IconPNG:  iconPNG,
		Sound:    sound,
		ClickURL: n.NotificationURL,
	}); err != nil {
		m.logger.Printf("service notification from %s: %v", key, err)
	}
}

func loadNotificationSound(path string) ([]byte, error) {
	f, err := os.Open(path)

	if err != nil {
		return nil, err
	}

	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, int64(notify.MaxSoundBytes)+1))

	if err != nil {
		return nil, err
	}

	if len(data) > notify.MaxSoundBytes {
		return nil, fmt.Errorf("sound file exceeds %d bytes", notify.MaxSoundBytes)
	}

	if _, err := notify.ValidateSound(data); err != nil {
		return nil, err
	}

	return data, nil
}
