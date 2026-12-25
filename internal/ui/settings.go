//go:build !nogui

package ui

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/logbook"
	"github.com/zeront4e/umbralink/internal/protocol"
)

// buildSettingsTab builds the settings tab: the current theme mode (a plain
// indicator - the toggle is the mode button in the top right) and the data
// directory - where the identity, server list, service list and preferences
// are stored - shown in full, with a way to relocate it. The default
// location is the untouched BaseDir.
// Like the other tabs, the header is fixed on top and the body scrolls, and
// the descriptive labels wrap, so the tab does not pin the window's minimum
// size to the full content.
func (a *App) buildSettingsTab() {
	a.settingsBody = newWrapStack(8)

	body, scroll := marginsScroll(a.settingsBody)
	a.settingsScroll = scroll

	a.settingsTab = container.NewBorder(
		container.NewPadded(container.NewVBox(
			widget.NewLabelWithStyle("Settings", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
			wrappingLabel("umbralink stores its settings on this device: your identity, saved servers, exposed services and preferences."),
			widget.NewSeparator(),
		)),
		nil, nil, nil,
		container.NewPadded(body),
	)

	a.refreshSettingsTab()
}

// refreshSettingsTab re-renders the settings tab (theme row + storage
// section). UI thread.
func (a *App) refreshSettingsTab() {
	if a.settingsTab == nil || a.settingsBody == nil {
		return
	}

	a.mu.Lock()

	dir := a.dataDir

	a.mu.Unlock()

	defaultDir, err := client.BaseDir()

	if err != nil {
		defaultDir = "(unknown)"
	}

	if dir == "" {
		// Not wired up (bare test app): show the default location.
		dir = defaultDir
	}

	isDefault := dir == defaultDir

	oldOffset := a.settingsScroll.Offset
	a.settingsBody.Objects = nil

	// --- Appearance -----------------------------------------------------
	// The mode is shown (icon + label) only - the actual toggle is the mode
	// button in the top right corner of the window. The indicator is kept
	// in sync by refreshModeIndicators whenever the mode changes.
	stackAdd(a.settingsBody, sectionLabel("Appearance"))

	a.settingsModeIcon = widget.NewIcon(a.modeIcon())
	a.settingsModeLabel = widget.NewLabel(a.modeLabel())

	stackAdd(a.settingsBody, container.NewHBox(a.settingsModeIcon, a.settingsModeLabel))
	stackAdd(a.settingsBody, wrappingLabel("The choice is saved and restored on the next start. Toggle it with the mode button in the top right corner."))
	stackAdd(a.settingsBody, widget.NewSeparator())

	// --- Connection / keep-alive ------------------------------------------
	stackAdd(a.settingsBody, sectionLabel("Connection"))

	a.mu.Lock()

	keepAlive := a.keepAlive
	idleDisconnect := a.idleDisconnect
	idleMinutes := int(a.idleTimeout / time.Minute)
	reconnectSeconds := int(a.reconnectMax / time.Second)

	a.mu.Unlock()

	// Attach OnChanged only AFTER SetChecked: Fyne fires OnChanged from
	// SetChecked, and the callbacks here save settings or rebuild this tab,
	// so attaching first would run them (and for idle, recurse infinitely)
	// while merely constructing the UI.
	keep := widget.NewCheck("Keep connection alive", nil)
	keep.SetChecked(keepAlive)
	keep.OnChanged = func(b bool) {
		a.mu.Lock()

		a.keepAlive = b

		a.mu.Unlock()

		a.saveSettings()
		a.applyConnectionSettings()
	}

	stackAdd(a.settingsBody, keep)
	stackAdd(a.settingsBody, wrappingLabel("Reconnects automatically after a network drop (Wi-Fi to mobile data, tunnels, sleeps). Off keeps the session only while the app is open: no reconnect and no Android background wake lock/notification. While on, an idle session uses roughly 1-3 KB per minute and wakes the radio about every 20 seconds."))

	idle := widget.NewCheck("Disconnect when idle", nil)
	idle.SetChecked(idleDisconnect)
	idle.OnChanged = func(b bool) {
		a.mu.Lock()

		a.idleDisconnect = b

		a.mu.Unlock()

		a.saveSettings()
		a.applyConnectionSettings()
		a.refreshSettingsTab() // enable/disable the timeout field
	}

	stackAdd(a.settingsBody, idle)
	stackAdd(a.settingsBody, wrappingLabel("When no app has used a tunneled port and no peer has used one of your services for the idle window, the session is closed so the device can sleep. It reconnects when you bring umbralink back to the foreground. Only active while keep-alive is on."))

	idleName := fmt.Sprintf("idle timeout (minutes, %d-%d)",
		client.MinIdleTimeoutMinutes, client.MaxIdleTimeoutMinutes)
	idleFieldObj, _ := a.newValueField(strconv.Itoa(idleMinutes), idleDisconnect, func() {
		a.showEditValueDialog(idleName, strconv.Itoa(idleMinutes), "", intRangeValidator(client.MinIdleTimeoutMinutes, client.MaxIdleTimeoutMinutes), func(text string) {
			n, err := strconv.Atoi(strings.TrimSpace(text))
			if err != nil {
				return
			}

			a.mu.Lock()
			a.idleTimeout = time.Duration(n) * time.Minute
			a.mu.Unlock()

			a.saveSettings()
			a.applyConnectionSettings()
			a.refreshSettingsTab()
		})
	})

	stackAdd(a.settingsBody, stackWith(newWrapStack(4),
		wrappingLabel(fmt.Sprintf("Idle timeout (minutes, %d-%d):",
			client.MinIdleTimeoutMinutes, client.MaxIdleTimeoutMinutes)),
		idleFieldObj))

	reconnectName := fmt.Sprintf("maximum reconnect delay (seconds, %d-%d)",
		client.MinReconnectMaxSeconds, client.MaxReconnectMaxSeconds)
	reconnectFieldObj, _ := a.newValueField(strconv.Itoa(reconnectSeconds), true, func() {
		a.showEditValueDialog(reconnectName, strconv.Itoa(reconnectSeconds), "", intRangeValidator(client.MinReconnectMaxSeconds, client.MaxReconnectMaxSeconds), func(text string) {
			n, err := strconv.Atoi(strings.TrimSpace(text))
			if err != nil {
				return
			}

			a.mu.Lock()
			a.reconnectMax = time.Duration(n) * time.Second
			a.mu.Unlock()

			a.saveSettings()
			a.applyConnectionSettings()
			a.refreshSettingsTab()
		})
	})

	stackAdd(a.settingsBody, stackWith(newWrapStack(4),
		wrappingLabel(fmt.Sprintf("Maximum reconnect delay (seconds, %d-%d):",
			client.MinReconnectMaxSeconds, client.MaxReconnectMaxSeconds)),
		reconnectFieldObj))
	stackAdd(a.settingsBody, wrappingLabel("The first retry is quick. The delay then doubles up to this value. The choice applies while a reconnect is in progress."))
	stackAdd(a.settingsBody, widget.NewSeparator())

	// --- Peer verification ------------------------------------------------
	stackAdd(a.settingsBody, sectionLabel("Peer verification"))

	strict := widget.NewCheck("Require verified peers", nil)
	strict.SetChecked(a.requireVerified)
	strict.OnChanged = func(b bool) {
		a.mu.Lock()

		a.requireVerified = b

		cl := a.cl
		if cl == nil && a.keeper != nil {
			cl = a.keeper.Session()
		}

		a.mu.Unlock()

		if cl != nil {
			cl.SetRequireVerified(b)
		}

		a.saveSettings()
		a.rebuildServicesTab()
	}

	stackAdd(a.settingsBody, strict)
	stackAdd(a.settingsBody, wrappingLabel("When enabled, tunnels to other clients are refused unless you have marked that peer's identity as verified in the Services tab. Applies immediately to the current connection and to future connections."))

	if a.trust != nil {
		stackAdd(a.settingsBody, fileRow("Peer verifications", a.trust.Path()))
	}

	a.buildNotificationSettingsSection()

	a.buildShortcutSettingsSection()

	a.buildHTTPAPISection()

	stackAdd(a.settingsBody, widget.NewSeparator())

	// --- Storage ----------------------------------------------------------
	stackAdd(a.settingsBody, sectionLabel("Storage"))

	// The path sits below its label (stacked, not side by side) and wraps,
	// so a long path reflows at the row's full width: a horizontal row gives
	// the wrapping label only its tiny minimum width (a few pixels), which
	// clipped the path to "/da" on the phone.
	dirLabel := wrappingLabel(dir)

	dirLabel.Importance = widget.HighImportance

	stackAdd(a.settingsBody, stackWith(newWrapStack(4),
		widget.NewLabel("Settings directory:"), dirLabel))

	if isDefault {
		stackAdd(a.settingsBody, widget.NewLabel("This is the default location (untouched)."))
	} else {
		stackAdd(a.settingsBody, wrappingLabel("Default location: "+defaultDir))
	}

	choose := widget.NewButton("Choose directory…", func() {
		d := dialog.NewFolderOpen(func(uri fyne.ListableURI, err error) {
			if err != nil || uri == nil {
				return
			}

			a.confirmDataDirChange(uri.Path())
		}, a.win)

		// Show first, then size. Fyne's Resize/MinSize dereference the dialog
		// window that only exists once Show has created it - calling Resize
		// before Show nil-derefs (a hard crash).
		d.Show()
		sizeFilePicker(d, a.win)
	})

	reset := widget.NewButton("Reset to default", func() {
		a.confirmDataDirChange(defaultDir)
	})

	if isDefault {
		reset.Disable()
	}

	// Compact (phone) width: stack the buttons so the row cannot overflow
	// the tab's minimum width (the same treatment the QR import dialog's
	// buttons get). Otherwise the usual single row.
	dirs := container.NewHBox(choose, reset)

	if a.compact {
		dirs = container.NewVBox(choose, reset)
	}

	stackAdd(a.settingsBody, dirs)

	stackAdd(a.settingsBody, widget.NewSeparator())
	stackAdd(a.settingsBody, widget.NewLabel("Files in this directory:"))
	stackAdd(a.settingsBody, fileRow("Identity", filePathOf(a.ident, dir, "identity.json")))
	stackAdd(a.settingsBody, fileRow("Server list", filePathOf(a.servers, dir, "servers.json")))
	stackAdd(a.settingsBody, fileRow("Services", filePathOf(a.services, dir, "myservices.json")))
	stackAdd(a.settingsBody, fileRow("Preferences", filePathOf(a.settings, dir, "settings.json")))
	stackAdd(a.settingsBody, fileRow("Log", a.logPath(dir)))
	stackAdd(a.settingsBody, fileRow("HTTP API settings and tokens", filepath.Join(dir, "http-api.json")))
	stackAdd(a.settingsBody, fileRow("HTTP API access log", filepath.Join(dir, "http-api-access.jsonl")))
	stackAdd(a.settingsBody, wrappingLabel("Choosing a new directory does NOT move the existing files - they stay where they are, and the new directory simply becomes where umbralink saves from then on."))

	a.settingsBody.Refresh()
	if a.settingsScroll != nil {
		a.settingsScroll.Refresh()
		a.settingsScroll.ScrollToOffset(oldOffset)
	}
}

// sectionLabel is a bold section header for the settings tab.
func sectionLabel(text string) *widget.Label {
	return widget.NewLabelWithStyle(text, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
}

// fileRow renders one entry of the storage section: the name on top and the
// full path wrapped beneath it. A path is a single long token (no spaces), so
// it only reflows line by line once it gets the row's full width - the old
// horizontal "name: path" row gave the wrapping path only its tiny minimum
// width (a few pixels), which clipped it to "/da" on the phone.
func fileRow(label, path string) fyne.CanvasObject {
	return stackWith(newWrapStack(2),
		widget.NewLabel(label), wrappingLabel(path))
}

// filePathOf returns the store's actual file path, falling back to the
// expected name in dir for stores that are not wired up (bare test apps).
func filePathOf(store interface{ Path() string }, dir, name string) string {
	if store != nil {
		if p := store.Path(); p != "" {
			return p
		}
	}

	return filepath.Join(dir, name)
}

// logPath is the log history file's path (the live logbook's own path when
// wired, otherwise the expected name in dir).
func (a *App) logPath(dir string) string {
	if a.logbook != nil {
		if p := a.logbook.Path(); p != "" {
			return p
		}
	}

	return filepath.Join(dir, "umbralink.log")
}

// confirmDataDirChange asks the user to confirm switching the data directory
// to dir, then performs the switch. UI thread.
func (a *App) confirmDataDirChange(dir string) {
	a.mu.Lock()

	cur := a.dataDir

	a.mu.Unlock()

	if cur == dir {
		return
	}

	dialog.NewConfirm("Change settings directory",
		"Switch the settings directory to the one below?\n\n"+dir+"\n\nThe existing files are NOT moved - they stay in the current directory. The new directory becomes where umbralink saves from then on (any files already there are used).",
		func(ok bool) {
			if ok {
				a.changeDataDir(dir)
			}
		}, a.win).Show()
}

// changeDataDir switches the data directory to dir: the stores are repointed
// and reloaded (the existing files are NOT copied across), and the choice is
// recorded in the default location so it survives a restart. UI thread.
func (a *App) changeDataDir(dir string) {
	dir = strings.TrimSpace(dir)

	if err := validateUserDataDir(dir); err != nil {
		dialogShowInfo(a.win, "Settings", err.Error())
		return
	}

	a.mu.Lock()

	oldDir := a.dataDir

	a.mu.Unlock()

	identPath := ""

	if a.ident != nil {
		identPath = a.ident.Path()
	}

	if identPath == "" || filepath.Dir(identPath) == oldDir {
		// The identity follows the data directory (an explicitly overridden
		// path, e.g. from the command line, stays where it is).
		identPath = filepath.Join(dir, "identity.json")
	}

	trustPath := filepath.Join(dir, "trust.json")

	if filepath.Dir(identPath) != dir {
		trustPath = filepath.Join(filepath.Dir(identPath), "trust.json")
	}

	// Validate and load everything from the candidate directory BEFORE
	// committing the pointer or touching the live session.
	ident, err := client.NewIdentityStore(identPath)

	if err != nil {
		dialogShowInfo(a.win, "Settings", err.Error())
		return
	}

	servers, err := client.NewServerStore(filepath.Join(dir, "servers.json"))

	if err != nil {
		dialogShowInfo(a.win, "Settings", err.Error())
		return
	}

	svcs, err := client.NewServiceStore(filepath.Join(dir, "myservices.json"))

	if err != nil {
		dialogShowInfo(a.win, "Settings", err.Error())
		return
	}

	settings, err := client.NewSettingsStore(dir)

	if err != nil {
		dialogShowInfo(a.win, "Settings", err.Error())
		return
	}

	prefs, err := settings.Load()

	if err != nil {
		dialogShowInfo(a.win, "Settings", "Could not read the settings: "+err.Error())
		return
	}

	trust, err := client.NewTrustStore(trustPath)

	if err != nil {
		dialogShowInfo(a.win, "Settings", "Could not read the peer trust store: "+err.Error())
		return
	}

	entries, err := servers.Load()

	if err != nil {
		dialogShowInfo(a.win, "Settings", "Could not read the server list: "+err.Error())
		return
	}

	mySvcs, err := svcs.Load()

	if err != nil {
		dialogShowInfo(a.win, "Settings", "Could not read the service list: "+err.Error())
		return
	}

	// Stop the live session and invalidate any in-flight dial before
	// swapping stores: an old session/keeper must never keep using the old
	// identity or mix old/new state.
	a.stopSession()

	if err := client.SetDataDir(dir); err != nil {
		dialogShowInfo(a.win, "Settings", "Could not remember the new location: "+err.Error())
		return
	}

	a.mu.Lock()

	a.dataDir = dir
	a.ident = ident
	a.servers = servers
	a.services = svcs
	a.settings = settings
	a.trust = trust
	a.entries = entries
	a.requireVerified = prefs.RequireVerified
	a.trustIntroShown = prefs.TrustIntroShown
	a.keepAlive = prefs.KeepAliveEnabled()
	a.idleDisconnect = prefs.IdleDisconnectEnabled()
	a.idleTimeout = prefs.IdleTimeout()
	a.reconnectMax = prefs.ReconnectMaxDelay()
	a.logEnabled = prefs.LoggingEnabled()
	a.logMinLevel = logbook.ParseLevel(prefs.LogMinLevel())
	a.logRetention = prefs.LogRetention()
	notifyMax, notifyWindow := prefs.NotificationRateLimit()
	a.notifyMax = notifyMax
	a.notifyWindowMinutes = int(notifyWindow / time.Minute)
	a.notifyMuted = copyBoolMap(prefs.NotificationMutedServices)
	a.notifyServiceSounds = copyStringMap(prefs.NotificationServiceSounds)
	a.notifyDefaultSound = prefs.NotificationDefaultSound
	a.warnedChanged = make(map[string]bool)
	// The unlocked keypair belonged to the previous data directory; the new
	// directory's identity must be unlocked (or generated) on its own.
	a.identity = nil

	a.selIdx = 0

	a.mySvcs = mySvcs

	a.mu.Unlock()

	if a.prism != nil {
		a.prism.mode = modeLight

		if prefs.Theme != client.ThemeLight {
			a.prism.mode = modeDark
		}

		if a.fyneApp != nil {
			a.fyneApp.Settings().SetTheme(a.prism)
		}
	}

	a.repointHTTPAPI(dir)
	a.refreshSettingsTab()
	a.refreshServersList()
	a.buildMyServicesList()
	a.refreshIdentityTab()
	// The log history lives in the data directory too. Point the live logbook
	// (and every logger that feeds it) at the new one.
	a.repointLogbook(dir)
	a.rebuildNotificationManager()
	a.applyConnectionSettings()
	a.setBars("Settings directory: " + dir)

	// The stores adopt whatever files already exist in the new directory, so
	// surface exactly what was picked up: choosing a directory from an
	// untrusted place (a downloaded folder, a shared mount) must not silently
	// load a foreign identity or a server list with verification-off entries
	// - the user sees the contents before they are ever used.
	dialogShowInfo(a.win, "Settings directory changed",
		"Files found in the new directory and now used: "+
			dataDirSummary(entries, mySvcs, ident.Exists() && filepath.Dir(identPath) == dir))
}

// dataDirSummary describes what a data-directory switch adopted from the new
// directory: the server count (with the verification-off entries called out
// separately, since those skip certificate verification entirely), the
// service count, and whether an identity was picked up too.
func dataDirSummary(entries []client.ServerEntry, services []protocol.Service, identityPresent bool) string {
	insecure := 0

	for _, e := range entries {
		if e.Insecure {
			insecure++
		}
	}

	identity := "no identity"

	if identityPresent {
		identity = "identity present"
	}

	return fmt.Sprintf("%d servers (%d with verification off), %d services, %s.",
		len(entries), insecure, len(services), identity)
}
