//go:build !nogui

package ui

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/notify"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/servicenotify"
)

const (
	notificationSoundsDir = "notification-sounds"
	notificationWorkDir   = "notifications"
)

func copyBoolMap(in map[string]bool) map[string]bool {
	out := make(map[string]bool, len(in))

	for k, v := range in {
		out[k] = v
	}

	return out
}

func copyStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))

	for k, v := range in {
		out[k] = v
	}

	return out
}

// rebuildNotificationManager builds the receiver-side notification manager
// for the current data directory and preferences. UI thread / startup.
func (a *App) rebuildNotificationManager() {
	a.mu.Lock()
	dir := a.dataDir
	logger := a.logger
	a.mu.Unlock()

	if logger == nil {
		logger = a.logger
	}

	if dir == "" {
		return
	}

	notifier := notify.New(notify.Options{
		WorkDir: filepath.Join(dir, notificationWorkDir),
		Logger:  logger,
	})

	mgr := servicenotify.New(notifier, logger, a.notificationSettingsSnapshot())

	a.mu.Lock()
	a.notifyMgr = mgr
	a.mu.Unlock()
}

func (a *App) notificationSettingsSnapshot() servicenotify.Settings {
	a.mu.Lock()
	defer a.mu.Unlock()

	dir := a.dataDir
	serviceSounds := make(map[string]string, len(a.notifyServiceSounds))

	for key, name := range a.notifyServiceSounds {
		if name != "" {
			serviceSounds[key] = filepath.Join(dir, notificationSoundsDir, name)
		}
	}

	defaultSound := ""

	if a.notifyDefaultSound != "" {
		defaultSound = filepath.Join(dir, notificationSoundsDir, a.notifyDefaultSound)
	}

	return servicenotify.Settings{
		MaxPerWindow:      a.notifyMax,
		Window:            time.Duration(a.notifyWindowMinutes) * time.Minute,
		Muted:             copyBoolMap(a.notifyMuted),
		DefaultSoundPath:  defaultSound,
		ServiceSoundPaths: serviceSounds,
	}
}

func (a *App) applyNotificationPreferences() {
	a.mu.Lock()
	mgr := a.notifyMgr
	a.mu.Unlock()

	if mgr != nil {
		mgr.Update(a.notificationSettingsSnapshot())
	}
}

func (a *App) handleServiceNotification(n protocol.ServiceNotification) {
	a.mu.Lock()
	mgr := a.notifyMgr
	a.mu.Unlock()

	if mgr == nil {
		return
	}

	mgr.Handle(n)
}

func (a *App) serviceNotificationMuted(owner, service string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.notifyMuted[servicenotify.ServiceKey(owner, service)]
}

func (a *App) serviceNotificationSoundOverride(owner, service string) string {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.notifyServiceSounds[servicenotify.ServiceKey(owner, service)]
}

// buildNotificationSettingsSection renders the global notification controls:
// rate limit and local default custom sound. Per-service mute/sound overrides
// live on the Services tab (Notifications button in each service row).
func (a *App) buildNotificationSettingsSection() {
	stackAdd(a.settingsBody, widget.NewSeparator())
	stackAdd(a.settingsBody, sectionLabel("Notifications"))

	stackAdd(a.settingsBody, wrappingLabel("Service notifications can be broadcast by other clients for services you can access. Mute or set a custom sound for an individual service from the Services tab."))

	a.mu.Lock()
	maxCount := a.notifyMax
	windowMinutes := a.notifyWindowMinutes
	defaultSound := a.notifyDefaultSound
	a.mu.Unlock()

	if maxCount <= 0 {
		maxCount = client.DefaultNotificationMaxPerWindow
	}

	if windowMinutes <= 0 {
		windowMinutes = client.DefaultNotificationWindowMin
	}

	maxName := fmt.Sprintf("notification limit (%d-%d per window)",
		client.MinNotificationMaxPerWindow, client.MaxNotificationMaxPerWindow)
	maxField, _ := a.newValueField(strconv.Itoa(maxCount), true, func() {
		a.showEditValueDialog(maxName, strconv.Itoa(maxCount), "", intRangeValidator(client.MinNotificationMaxPerWindow, client.MaxNotificationMaxPerWindow), func(text string) {
			n, err := strconv.Atoi(strings.TrimSpace(text))
			if err != nil {
				return
			}

			a.mu.Lock()
			a.notifyMax = n
			a.mu.Unlock()
			a.saveSettings()
			a.applyNotificationPreferences()
			a.refreshSettingsTab()
		})
	})

	windowName := fmt.Sprintf("notification window (minutes, %d-%d)",
		client.MinNotificationWindowMinutes, client.MaxNotificationWindowMinutes)
	windowField, _ := a.newValueField(strconv.Itoa(windowMinutes), true, func() {
		a.showEditValueDialog(windowName, strconv.Itoa(windowMinutes), "", intRangeValidator(client.MinNotificationWindowMinutes, client.MaxNotificationWindowMinutes), func(text string) {
			n, err := strconv.Atoi(strings.TrimSpace(text))
			if err != nil {
				return
			}

			a.mu.Lock()
			a.notifyWindowMinutes = n
			a.mu.Unlock()
			a.saveSettings()
			a.applyNotificationPreferences()
			a.refreshSettingsTab()
		})
	})

	stackAdd(a.settingsBody, stackWith(newWrapStack(4),
		wrappingLabel("Maximum service notifications per time window:"),
		maxField,
		wrappingLabel("Time window (minutes, 1-1440):"),
		windowField,
	))
	stackAdd(a.settingsBody, wrappingLabel(fmt.Sprintf("Default: %d notifications per %d minute. Notifications over the limit are dropped and logged. The limit applies across all services.",
		client.DefaultNotificationMaxPerWindow, client.DefaultNotificationWindowMin)))

	soundSummary := "Global custom sound: none (use the service sound or the OS default)."
	if defaultSound != "" {
		soundSummary = "Global custom sound: configured."
	}

	soundLabel := wrappingLabel(soundSummary)

	chooseBtn := widget.NewButtonWithIcon("Choose global sound…", laFileAudioIcon(), func() {
		a.chooseNotificationSound(func(filename string) {
			a.mu.Lock()
			a.notifyDefaultSound = filename
			a.mu.Unlock()
			a.saveSettings()
			a.applyNotificationPreferences()
			a.refreshSettingsTab()
		})
	})

	clearBtn := widget.NewButton("Clear", func() {
		a.mu.Lock()
		a.notifyDefaultSound = ""
		a.mu.Unlock()
		a.saveSettings()
		a.applyNotificationPreferences()
		a.refreshSettingsTab()
	})

	if defaultSound == "" {
		clearBtn.Disable()
	}

	buttons := container.NewHBox(chooseBtn, clearBtn)

	if a.compact {
		buttons = container.NewVBox(chooseBtn, clearBtn)
	}

	stackAdd(a.settingsBody, soundLabel)
	stackAdd(a.settingsBody, buttons)
	stackAdd(a.settingsBody, wrappingLabel("Sound precedence: per-service override (Services tab) > this global sound > the service sound set in the server UI > the OS default notification sound. Supported formats: WAV, OGG Vorbis, MP3 (max 2 MiB, 15 seconds)."))
}

// showServiceNotificationsDialog opens the per-service notification settings
// (mute toggle and local sound override). UI thread.
func (a *App) showServiceNotificationsDialog(owner, service string) {
	key := servicenotify.ServiceKey(owner, service)

	a.mu.Lock()
	muted := a.notifyMuted[key]
	soundFile := a.notifyServiceSounds[key]
	a.mu.Unlock()

	muteCheck := widget.NewCheck("Mute notifications", nil)
	muteCheck.SetChecked(muted)
	muteCheck.OnChanged = func(b bool) {
		a.mu.Lock()

		if b {
			if a.notifyMuted == nil {
				a.notifyMuted = make(map[string]bool)
			}

			a.notifyMuted[key] = true
		} else {
			delete(a.notifyMuted, key)
		}

		a.mu.Unlock()
		a.saveSettings()
		a.applyNotificationPreferences()
		a.rebuildServicesTab()
	}

	soundLabel := wrappingLabel(serviceSoundSummary(soundFile))

	var clearBtn *widget.Button

	clearBtn = widget.NewButton("Use global/service sound", func() {
		a.mu.Lock()
		delete(a.notifyServiceSounds, key)
		a.mu.Unlock()
		a.saveSettings()
		a.applyNotificationPreferences()
		soundLabel.SetText(serviceSoundSummary(""))
		soundLabel.Refresh()
		clearBtn.Disable()
	})

	if soundFile == "" {
		clearBtn.Disable()
	}

	chooseBtn := widget.NewButtonWithIcon("Choose custom sound…", laFileAudioIcon(), func() {
		a.chooseNotificationSound(func(filename string) {
			a.mu.Lock()

			if a.notifyServiceSounds == nil {
				a.notifyServiceSounds = make(map[string]string)
			}

			a.notifyServiceSounds[key] = filename
			a.mu.Unlock()
			a.saveSettings()
			a.applyNotificationPreferences()
			soundLabel.SetText(serviceSoundSummary(filename))
			soundLabel.Refresh()
			clearBtn.Enable()
		})
	})

	// Keep every control width-bounded. A wrapped description, a short
	// check label and vertically stacked (full-width) buttons prevent the
	// modal from acquiring a horizontal minimum width on a phone. The body
	// uses newWrapStack so wrapped text is measured at the real dialog width
	// before the next control is placed below it.
	body := stackWith(newWrapStack(8),
		wrappingLabelWithStyle(owner+"/"+service, fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		wrappingLabel("Muting discards notifications for this service silently. A custom sound overrides the global and service sounds for this service on this device."),
		muteCheck,
		soundLabel,
		chooseBtn,
		clearBtn,
	)

	contentWidth := dialogWidth(a.win) - dialogContentPadding
	scroll := container.NewVScroll(newMaxWidthContent(body, contentWidth))
	scroll.Direction = container.ScrollVerticalOnly

	// The service name lives in the wrapped body, not in the dialog title:
	// a long title cannot wrap and would widen the modal off a phone screen.
	d := dialog.NewCustom("Notifications", "Close", shadowlessScroll(scroll), a.win)
	fitScrollDialogToCanvas(a.win, d, scroll, body)
	d.Show()
}

func serviceSoundSummary(filename string) string {
	if filename == "" {
		return "Sound: using global/service sound."
	}

	return "Sound: custom per-service sound configured."
}

// chooseNotificationSound picks a sound file, validates it, stores it in the
// client data directory and invokes onChosen with the stored filename.
func (a *App) chooseNotificationSound(onChosen func(filename string)) {
	a.mu.Lock()
	dir := a.dataDir
	a.mu.Unlock()

	pickSoundFile(a.win, func(data []byte, err error) {
		if err != nil {
			showErrorModal(a.win, "Notification sound", "Could not read the sound file: "+err.Error(), nil)
			return
		}

		if data == nil {
			return // canceled
		}

		filename, err := storeNotificationSound(dir, data)

		if err != nil {
			showErrorModal(a.win, "Notification sound", err.Error(), nil)
			return
		}

		onChosen(filename)
	})
}

func pickSoundFile(win fyne.Window, cb func(data []byte, err error)) {
	d := dialog.NewFileOpen(func(rc fyne.URIReadCloser, err error) {
		if err != nil {
			cb(nil, err)
			return
		}

		if rc == nil {
			cb(nil, nil)
			return
		}

		data, readErr := io.ReadAll(io.LimitReader(rc, int64(notify.MaxSoundBytes)+1))
		_ = rc.Close()

		if readErr != nil {
			cb(nil, readErr)
			return
		}

		if len(data) > notify.MaxSoundBytes {
			cb(nil, errors.New("the sound file is too large (max 2 MiB)"))
			return
		}

		cb(data, nil)
	}, win)

	d.SetFilter(storage.NewExtensionFileFilter([]string{".wav", ".ogg", ".mp3"}))
	d.SetTitleText("Choose a notification sound (WAV, OGG or MP3)")
	d.Show()
	sizeFilePicker(d, win)
}

func storeNotificationSound(dir string, data []byte) (string, error) {
	if dir == "" {
		return "", errors.New("no client data directory is available")
	}

	ext, err := notify.ValidateSound(data)

	if err != nil {
		return "", fmt.Errorf("invalid notification sound: %w", err)
	}

	sum := sha256.Sum256(data)
	name := hex.EncodeToString(sum[:]) + "." + ext

	soundsDir := filepath.Join(dir, notificationSoundsDir)

	if err := os.MkdirAll(soundsDir, 0o700); err != nil {
		return "", fmt.Errorf("create notification sound directory: %w", err)
	}

	path := filepath.Join(soundsDir, name)

	if st, err := os.Stat(path); err == nil && !st.IsDir() && st.Size() == int64(len(data)) {
		return name, nil
	}

	f, err := os.CreateTemp(soundsDir, ".sound-*.tmp")

	if err != nil {
		return "", err
	}

	tmp := f.Name()

	defer func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}()

	if err := f.Chmod(0o600); err != nil {
		return "", err
	}

	if _, err := f.Write(data); err != nil {
		return "", err
	}

	if err := f.Close(); err != nil {
		return "", err
	}

	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}

	return name, nil
}
