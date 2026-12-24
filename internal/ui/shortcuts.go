//go:build !nogui

package ui

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/platform"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/shortcut"
)

func (a *App) forwardShortcutRequests() {
	if a.shortcutInst == nil {
		return
	}

	for {
		select {
		case id := <-a.shortcutInst.Requests:
			if id == "" {
				fyne.Do(func() {
					if a.win != nil {
						a.win.RequestFocus()
					}
				})
				continue
			}

			select {
			case a.shortcutQueue <- id:
			case <-a.done:
				return
			}
		case <-a.done:
			return
		}
	}
}

func (a *App) forwardPlatformShortcutRequests() {
	q := shortcut.LaunchQueue(a.dataDir, a.done)
	if q == nil {
		return
	}

	for id := range q {
		select {
		case a.shortcutQueue <- id:
		case <-a.done:
			return
		}
	}
}

func (a *App) shortcutLoop() {
	// Let the window come up before a cold-launch shortcut can open a modal.
	select {
	case <-time.After(350 * time.Millisecond):
	case <-a.done:
		return
	}

	for {
		select {
		case id := <-a.shortcutQueue:
			a.activateShortcut(id)
		case <-a.done:
			return
		}
	}
}

type shortcutAccessKind int

const (
	accessOK shortcutAccessKind = iota
	accessLocalMissing
	accessNoServer
	accessOtherServer
	accessConnecting
	accessMissingService
	accessOwnerOffline
	accessKeyChanged
	accessNotConnected
)

type shortcutAccess struct {
	kind  shortcutAccessKind
	entry *client.ServerEntry
	other string
}

func cloneEntry(e client.ServerEntry) *client.ServerEntry {
	c := e
	return &c
}

// shortcutAccessState answers the policy question "may this shortcut open
// now?" from the live session and topology. It never looks at the URI.
func (a *App) shortcutAccessState(ref shortcut.ServiceRef) shortcutAccess {
	a.mu.Lock()
	defer a.mu.Unlock()

	if ref.Local {
		for _, svc := range a.mySvcs {
			if svc.Name == ref.Service {
				return shortcutAccess{kind: accessOK}
			}
		}

		return shortcutAccess{kind: accessLocalMissing}
	}

	var target *client.ServerEntry
	for i := range a.entries {
		if a.entries[i].ID == ref.ServerID {
			target = cloneEntry(a.entries[i])
			break
		}
	}

	if target == nil {
		return shortcutAccess{kind: accessNoServer}
	}

	activeID := ""
	if a.cl != nil && a.connected != nil {
		activeID = a.connected.ID
	}

	if activeID != "" && activeID != ref.ServerID {
		name := activeID
		if a.connected != nil {
			name = a.connected.Name
		}

		return shortcutAccess{kind: accessOtherServer, entry: target, other: name}
	}

	if activeID == ref.ServerID {
		for _, peer := range a.topo.Peers {
			match := (ref.IsServer && peer.IsServer) || (!ref.IsServer && !peer.IsServer && peer.ID == ref.PeerID)
			if !match {
				continue
			}

			if !ref.IsServer && ref.PeerKey != "" && peer.Key != ref.PeerKey {
				return shortcutAccess{kind: accessKeyChanged}
			}

			for _, svc := range peer.Services {
				if svc.Name != ref.Service {
					continue
				}

				if !peer.Online {
					return shortcutAccess{kind: accessOwnerOffline}
				}

				return shortcutAccess{kind: accessOK}
			}

			return shortcutAccess{kind: accessMissingService}
		}

		return shortcutAccess{kind: accessMissingService}
	}

	// A keeper reconnect for the target server is already in progress.
	if a.reconnecting && a.sessionEntry != nil && a.sessionEntry.ID == ref.ServerID {
		return shortcutAccess{kind: accessConnecting, entry: target}
	}

	if a.connecting {
		var selected *client.ServerEntry
		if a.selIdx >= 0 && a.selIdx < len(a.entries) {
			selected = &a.entries[a.selIdx]
		}

		if selected != nil && selected.ID == ref.ServerID {
			return shortcutAccess{kind: accessConnecting, entry: target}
		}

		if selected != nil {
			return shortcutAccess{kind: accessOtherServer, entry: target, other: selected.Name}
		}
	}

	return shortcutAccess{kind: accessNotConnected, entry: target}
}

func (a *App) confirmOnUI(title, message string) bool {
	result := make(chan bool, 1)

	fyne.Do(func() {
		d := dialog.NewConfirm(title, message, func(ok bool) {
			result <- ok
		}, a.win)
		d.SetConfirmImportance(widget.HighImportance)
		d.Show()
	})

	return <-result
}

func (a *App) unlockForShortcut() (*client.Identity, error) {
	type result struct {
		id  *client.Identity
		err error
	}
	ch := make(chan result, 1)

	fyne.Do(func() {
		a.promptIdentity(func(id *client.Identity, err error) {
			ch <- result{id, err}
		})
	})

	r := <-ch
	return r.id, r.err
}

func (a *App) connectForShortcut(entry *client.ServerEntry, id *client.Identity) {
	a.mu.Lock()
	for i := range a.entries {
		if a.entries[i].ID == entry.ID {
			a.selIdx = i
			break
		}
	}
	a.connecting = true
	a.userDisconnected = false
	a.lastStopIdle = false
	a.lastConnectErr = nil
	a.mu.Unlock()

	fyne.Do(func() {
		a.setBars("Connecting to " + entry.Name + "…")
		a.refreshServersList()
	})

	go a.startClient(entry, id, true)
}

func (a *App) shortcutMessage(title, text string) {
	fyne.Do(func() {
		showErrorModal(a.win, title, text, nil)
	})
}

func (a *App) shortcutServiceName(rec shortcut.Shortcut) string {
	if rec.Label != "" {
		return rec.Label
	}

	return rec.Service.Service
}

func (a *App) activateShortcut(id string) {
	if !shortcut.ValidID(id) {
		return
	}

	rec, err := a.shortcutStore.Get(id)
	if errors.Is(err, shortcut.ErrNotFound) {
		a.shortcutMessage("Shortcut not found", "This shortcut is no longer configured in umbralink. Delete its native launcher entry and create a new shortcut from the Services tab.")
		return
	}

	if err != nil {
		a.shortcutMessage("Could not open shortcut", err.Error())
		return
	}

	a.logger.Printf("shortcut requested: %q (%s)", rec.Label, rec.Service.Service)

	deadline := time.Now().Add(45 * time.Second)

	for {
		state := a.shortcutAccessState(rec.Service)

		if state.kind == accessNotConnected || state.kind == accessConnecting {
			a.mu.Lock()
			connecting := a.connecting || a.reconnecting
			lastErr := a.lastConnectErr
			a.mu.Unlock()

			if !connecting && lastErr != nil {
				a.shortcutMessage("Could not connect", fmt.Sprintf("The shortcut needs the server %q, but connecting failed:\n\n%v", state.entry.Name, lastErr))
				return
			}
		}

		switch state.kind {
		case accessOK:
			if _, err := shortcut.ValidateURI(rec.URI); err != nil {
				a.shortcutMessage("Could not open "+a.shortcutServiceName(rec), err.Error())
				return
			}

			if err := platform.OpenURL(rec.URI); err != nil {
				a.shortcutMessage("Could not open "+a.shortcutServiceName(rec),
					"The shortcut is available, but the operating system could not open "+shortcut.RedactURI(rec.URI)+": "+err.Error())
				return
			}

			fyne.Do(func() {
				a.setBars("Opened " + shortcut.RedactURI(rec.URI))
			})

			return

		case accessLocalMissing:
			a.shortcutMessage("Service not available",
				"The service "+rec.Service.Service+" is no longer configured on this client. Edit the shortcut or remove it from My services.")
			return

		case accessNoServer:
			a.shortcutMessage("Server not found",
				"The server saved for this shortcut no longer exists in umbralink. Recreate the shortcut from the service after adding the server again.")
			return

		case accessOtherServer:
			if state.entry == nil {
				return
			}

			ok := a.confirmOnUI("Switch server?",
				fmt.Sprintf("Opening %q needs the server %q. Connecting will disconnect the current session with %q.", a.shortcutServiceName(rec), state.entry.Name, state.other))
			if !ok {
				return
			}

			a.stopSession()
			fyne.Do(func() {
				a.setBars("Not connected")
				a.refreshServersList()
				a.rebuildServicesTab()
			})

			idn, err := a.unlockForShortcut()
			if err != nil {
				a.shortcutMessage("Could not unlock your identity", err.Error())
				return
			}
			if idn == nil {
				return
			}

			a.connectForShortcut(state.entry, idn)
			deadline = time.Now().Add(45 * time.Second)

		case accessNotConnected:
			if state.entry == nil {
				return
			}

			idn, err := a.unlockForShortcut()
			if err != nil {
				a.shortcutMessage("Could not unlock your identity", err.Error())
				return
			}
			if idn == nil {
				return
			}

			a.connectForShortcut(state.entry, idn)
			deadline = time.Now().Add(45 * time.Second)

		case accessConnecting:
			if time.Now().After(deadline) {
				a.shortcutMessage("Still connecting",
					fmt.Sprintf("umbralink is still connecting to %q. The shortcut was not opened. Try again once the Services tab shows the server as connected.", state.entry.Name))
				return
			}

		case accessMissingService:
			a.shortcutMessage("Service not accessible",
				fmt.Sprintf("The shortcut needs %q, but that service is not available on the current connection. It may be disabled, no longer shared with this client, or its owner may be offline. Make the service available, then try the shortcut again.", rec.Service.Service))
			return

		case accessOwnerOffline:
			a.shortcutMessage("Owner offline",
				fmt.Sprintf("The shortcut needs %q, but the client that provides it is offline. Connect that client, then try the shortcut again.", rec.Service.Service))
			return

		case accessKeyChanged:
			a.shortcutMessage("Service identity changed",
				fmt.Sprintf("The shortcut for %q is bound to a different identity key than the one this peer now advertises. It will not open until you deliberately recreate the shortcut from the service.", rec.Service.Service))
			return

		default:
			a.shortcutMessage("Service not accessible",
				"This service cannot be reached from the current connection. Check the Services tab and try again.")
			return
		}

		// Connection is in flight: keep waiting until it resolves, fails or
		// reaches the deadline. Never open the URI speculatively.
		time.Sleep(150 * time.Millisecond)
	}
}

// shortcutRecordFor returns the record and native presence for a service.
func (a *App) shortcutRecordFor(ref shortcut.ServiceRef) (shortcut.Shortcut, bool, bool) {
	rec, ok, err := a.shortcutStore.FindByService(ref)
	if err != nil || !ok {
		return shortcut.Shortcut{}, false, false
	}

	return rec, true, a.shortcutNative != nil && a.shortcutNative.Exists(rec.ID)
}

func (a *App) shortcutRefForPeer(peer protocol.Peer, service string) shortcut.ServiceRef {
	a.mu.Lock()
	serverID := ""
	if a.connected != nil {
		serverID = a.connected.ID
	}
	a.mu.Unlock()

	return shortcut.ServiceRef{
		ServerID: serverID,
		PeerID:   peer.ID,
		IsServer: peer.IsServer,
		PeerKey:  peer.Key,
		Service:  service,
	}
}

func (a *App) shortcutRefForLocal(service string) shortcut.ServiceRef {
	return shortcut.ServiceRef{Local: true, Service: service}
}

func (a *App) showShortcutEditor(ref shortcut.ServiceRef, serviceName, icon string, defaultURL string) {
	if a.shortcutNative == nil || !a.shortcutNative.Supported() {
		platformName := "this operating system"
		if a.shortcutNative != nil {
			platformName = a.shortcutNative.Platform()
		}
		dialogShowInfo(a.win, "Shortcuts unavailable", "Native shortcuts are not supported on "+platformName+".")
		return
	}

	existing, found, _ := a.shortcutStore.FindByService(ref)

	nameEntry := widget.NewEntry()
	nameEntry.SetPlaceHolder("Shortcut name")
	nameEntry.Validator = func(s string) error {
		rec := shortcut.Shortcut{ID: "00000000000000000000000000000000", Label: s, URI: "https://example.invalid", Service: ref}
		if err := rec.Validate(); err != nil {
			return errors.New(strings.TrimPrefix(err.Error(), shortcut.ErrInvalid.Error()+": "))
		}
		return nil
	}

	uriEntry := widget.NewEntry()
	uriEntry.SetPlaceHolder("https://host:port or customappid://open")
	uriEntry.Validator = func(s string) error {
		if _, err := shortcut.ValidateURI(strings.TrimSpace(s)); err != nil {
			return errors.New(strings.TrimPrefix(err.Error(), shortcut.ErrInvalid.Error()+": "))
		}
		return nil
	}

	title := "Create shortcut"
	label := "Create shortcut"
	if found {
		title, label = "Edit shortcut", "Save shortcut"
		nameEntry.SetText(existing.Label)
		uriEntry.SetText(existing.URI)
	} else {
		nameEntry.SetText(serviceName)
		uriEntry.SetText(defaultURL)
	}

	showFormDialog(a.win, title, label, "Cancel", []*widget.FormItem{
		widget.NewFormItem("Name", nameEntry),
		widget.NewFormItem("URL to open", uriEntry),
	}, func(ok bool) {
		if !ok {
			return
		}

		rec := existing
		if !found {
			id, err := shortcut.NewID()
			if err != nil {
				a.shortcutMessage("Could not create shortcut", err.Error())
				return
			}
			rec.ID = id
		}
		rec.Label = strings.TrimSpace(nameEntry.Text)
		rec.URI = strings.TrimSpace(uriEntry.Text)
		rec.Service = ref
		rec.Icon = base64.StdEncoding.EncodeToString(shortcut.IconFor(icon))
		rec.Touch(time.Now())

		if err := rec.Validate(); err != nil {
			a.shortcutMessage("Invalid shortcut", err.Error())
			return
		}

		saved, err := a.shortcutStore.Save(rec)
		if err != nil {
			a.shortcutMessage("Could not save shortcut", err.Error())
			return
		}

		go func() {
			if found && a.shortcutNative != nil && !a.shortcutNative.Exists(saved.ID) {
				// Editing a stored shortcut must not resurrect a native entry
				// the user removed outside umbralink. Remove + Create is the
				// explicit path for a fresh native shortcut.
				fyne.Do(func() {
					a.setBars("Shortcut saved")
					a.refreshShortcutRows()
				})
				return
			}

			err := a.shortcutNative.Install(saved)
			fyne.Do(func() {
				switch {
				case errors.Is(err, shortcut.ErrPinRequested):
					a.setBars("Confirm the shortcut for " + saved.Label + " in your launcher")
				case err != nil:
					a.shortcutMessage("Shortcut saved, but not created", err.Error())
				default:
					a.setBars("Shortcut ready: " + saved.Label)
				}
				a.refreshShortcutRows()
			})
		}()
	}).Show()
}

func (a *App) removeShortcut(ref shortcut.ServiceRef) {
	rec, found, _ := a.shortcutStore.FindByService(ref)
	if !found {
		return
	}

	// This runs on the Fyne UI goroutine. Never block it waiting for a
	// callback scheduled with fyne.Do: the modal could not appear and the
	// Android client would freeze (and eventually be killed as unresponsive).
	// Hand the actual removal to a worker only after the user confirms.
	confirm := dialog.NewConfirm("Remove shortcut?",
		fmt.Sprintf("Remove the native shortcut and its saved URL for %q? The service itself is not changed.", rec.Label),
		func(ok bool) {
			if !ok {
				return
			}

			go a.removeShortcutConfirmed(rec)
		}, a.win)
	confirm.SetConfirmImportance(widget.DangerImportance)
	confirm.Show()
}

func (a *App) removeShortcutConfirmed(rec shortcut.Shortcut) {
	// Removing the stored configuration is the user's intent. The native
	// cleanup is an attempt on top of it. Always drop the record so the
	// regular Create shortcut action is available again even when a launcher
	// refuses to remove its copy.
	nativeErr := error(nil)
	if a.shortcutNative != nil {
		nativeErr = a.shortcutNative.Remove(rec.ID)
	}
	storeErr := a.shortcutStore.Delete(rec.ID)

	fyne.Do(func() {
		switch {
		case storeErr != nil:
			a.shortcutMessage("Could not remove shortcut", storeErr.Error())
		case nativeErr != nil:
			a.setBars("Shortcut removed")
			a.shortcutMessage("Shortcut removed, but native cleanup was incomplete",
				"The saved shortcut was removed. The operating system did not confirm removal of its menu or home-screen entry:\n\n"+nativeErr.Error())
		default:
			a.setBars("Shortcut removed")
		}
		a.refreshShortcutRows()
	})
}

func (a *App) refreshShortcutRows() {
	a.refreshServersList()
	a.rebuildServicesTab()
}

func (a *App) shortcutRowButtons(ref shortcut.ServiceRef, serviceName, icon, defaultURL string) []fyne.CanvasObject {
	if a.shortcutNative == nil || !a.shortcutNative.Supported() {
		return nil
	}

	_, found, _ := a.shortcutRecordFor(ref)

	// A stored shortcut is edited or removed, never silently recreated just
	// because its native entry disappeared. Removal clears the record. The
	// regular Create shortcut action then installs a fresh native entry.
	text := "Create shortcut"
	if found {
		text = "Edit shortcut"
	}

	btn := widget.NewButtonWithIcon(text, laExternalLinkIcon(), func() {
		a.showShortcutEditor(ref, serviceName, icon, defaultURL)
	})
	btn.Importance = widget.LowImportance

	var rm *widget.Button
	if found {
		rm = widget.NewButtonWithIcon("Remove shortcut", laTrashIcon(), func() {
			a.removeShortcut(ref)
		})
		rm.Importance = widget.LowImportance
	}

	// On a phone the labels are needed just as much as on desktop. Stack the
	// actions instead of dropping their text or clipping them in one row.
	if a.compact {
		out := []fyne.CanvasObject{container.NewHBox(btn)}
		if rm != nil {
			out = append(out, container.NewHBox(rm))
		}
		return out
	}

	objects := []fyne.CanvasObject{btn}
	if rm != nil {
		objects = append(objects, rm)
	}

	return []fyne.CanvasObject{container.NewHBox(objects...)}
}

func (a *App) buildShortcutSettingsSection() {
	stackAdd(a.settingsBody, widget.NewSeparator())
	stackAdd(a.settingsBody, sectionLabel("Service shortcuts"))
	stackAdd(a.settingsBody, wrappingLabel("Shortcuts launch umbralink and open the URL you configure for a service. Manage them here even when a service or server is currently unavailable."))

	manage := widget.NewButton("Manage shortcuts…", func() {
		a.showShortcutManager()
	})
	stackAdd(a.settingsBody, manage)
}

func (a *App) showShortcutManager() {
	list, err := a.shortcutStore.List()
	if err != nil {
		a.shortcutMessage("Could not load shortcuts", err.Error())
		return
	}

	var d *dialog.CustomDialog
	var content *fyne.Container

	rebuild := func() {
		list, err = a.shortcutStore.List()
		if err != nil {
			a.shortcutMessage("Could not load shortcuts", err.Error())
			return
		}

		content.Objects = nil
		if len(list) == 0 {
			content.Add(wrappingLabel("No service shortcuts yet. Open a service in the Services or My services tab and choose Shortcut."))
			content.Refresh()
			return
		}

		for _, rec := range list {
			rec := rec
			state := "available"
			if a.shortcutNative == nil || !a.shortcutNative.Exists(rec.ID) {
				state = "native shortcut missing"
			}

			edit := widget.NewButtonWithIcon("Edit", laEditIcon(), func() {
				a.showShortcutEditor(rec.Service, rec.Service.Service, rec.Icon, rec.URI)
				d.Hide()
			})
			edit.Importance = widget.LowImportance

			remove := widget.NewButtonWithIcon("Remove", laTrashIcon(), func() {
				a.removeShortcut(rec.Service)
				d.Hide()
			})
			remove.Importance = widget.LowImportance

			row := container.NewVBox(
				wrappingLabelWithStyle(rec.Label, fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
				wrappingLabel(shortcut.RedactURI(rec.URI)),
				wrappingLabel(rec.Service.Service+" · "+state),
				container.NewHBox(edit, remove),
			)
			content.Add(row)
			content.Add(widget.NewSeparator())
		}
		content.Refresh()
	}

	content = container.NewVBox()
	rebuild()
	scroll := container.NewVScroll(content)
	scroll.SetMinSize(fyne.NewSize(420, 340))

	closeBtn := widget.NewButton("Close", func() {
		d.Hide()
	})
	d = dialog.NewCustomWithoutButtons("Service shortcuts", container.NewBorder(nil, container.NewHBox(closeBtn), nil, nil, scroll), a.win)
	d.Show()
}

// shortcutStyleDefault is used by the service rows to avoid duplicating the
// no-default-URL case.
func shortcutDefaultURL(peer protocol.Peer, svc protocol.Service, self string) string {
	if svc.HTTP {
		if u, ok := peerServiceURL(peer, svc, self); ok {
			return u
		}
	}

	return ""
}
