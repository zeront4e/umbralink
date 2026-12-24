//go:build !nogui

package ui

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
)

// buildMyServicesTab builds the "My services" tab: the management of this
// client's own exposed services (add / edit / remove). The header is fixed on
// top and the list scrolls: the scroll caps the tab's minimum height while
// the wrapping labels keep its minimum width small (AppTabs reports the
// maximum min size of all tab contents).
func (a *App) buildMyServicesTab() {
	a.myServicesBody = newWrapStack(8)

	body, scroll := marginsScroll(a.myServicesBody)
	a.myServicesScroll = scroll

	a.announceBtn = widget.NewButtonWithIcon("Announce services", laPlayIcon(), func() {
		a.announceMyServices()
	})
	a.announceBtn.Disable()

	a.myServicesTab = container.NewBorder(
		container.NewPadded(container.NewVBox(
			widget.NewLabelWithStyle("My services", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
			wrappingLabel("Services this device exposes. They are announced to the server and reachable by other clients (subject to the server's access rules)."),
			widget.NewButtonWithIcon("Add my service", laPlusIcon(), func() {
				a.showMyServiceDialog(nil)
			}),
			a.announceBtn,
			widget.NewSeparator(),
		)),
		nil, nil, nil,
		container.NewPadded(body),
	)

	a.buildMyServicesList()
}

// buildMyServicesList re-renders the "my services" rows from the current
// state. UI thread.
func (a *App) buildMyServicesList() {
	a.mu.Lock()

	svcs := a.mySvcs

	svcStatus := make(map[string]bool, len(a.svcStatus))

	for k, v := range a.svcStatus {
		svcStatus[k] = v
	}

	self := ""

	if a.cl != nil {
		self = a.cl.Name()
	}

	a.mu.Unlock()

	if a.announceBtn != nil {
		if len(svcs) == 0 || self == "" {
			a.announceBtn.Disable()
		} else {
			a.announceBtn.Enable()
		}
	}

	a.renderMyServicesList(svcs, self, svcStatus)
}

var myServicesRenderMu sync.Mutex

// renderMyServicesList renders the "my services" rows from the given data.
// UI thread.
func (a *App) renderMyServicesList(svcs []protocol.Service, self string, svcStatus map[string]bool) {
	myServicesRenderMu.Lock()
	defer myServicesRenderMu.Unlock()

	body := a.myServicesBody
	if a.myServicesScroll != nil {
		off := a.myServicesScroll.Offset
		defer func() {
			body.Refresh()
			a.myServicesScroll.Refresh()
			a.myServicesScroll.ScrollToOffset(off)
			if a.win != nil && a.win.Canvas() != nil {
				a.win.Canvas().Refresh(a.myServicesTab)
			}
		}()
	}

	if len(svcs) == 0 {
		// No placeholder text: the tab's "Add my service" action already
		// explains the empty state, and a transient label in the scroll body
		// left ghost pixels on Android.
		body.Objects = nil
		body.Refresh()

		if a.announceBtn != nil {
			a.announceBtn.Disable()
		}

		return
	}

	if a.announceBtn != nil {
		if self == "" {
			a.announceBtn.Disable()
		} else {
			a.announceBtn.Enable()
		}
	}

	body.Objects = nil

	for i := range svcs {
		stackAdd(body, a.myServiceRow(svcs[i], self, svcStatus))
	}
}

// myServiceRow renders one of this client's own services: its name, its
// ports, and (when connected) the reachability the client probes locally,
// plus the management actions. Own services are reached locally, since this
// client binds no listener at its own peer IP.
func (a *App) myServiceRow(svc protocol.Service, self string, svcStatus map[string]bool) fyne.CanvasObject {
	ports := make([]string, 0, len(svc.Ports))

	for _, p := range svc.Ports {
		ports = append(ports, fmt.Sprintf("%d/%s", p.Port, p.Protocol))
	}

	desc := ""

	if svc.Description != "" {
		desc = " - " + svc.Description
	}

	// The name and ports are the center content (full width minus the right
	// actions): Fyne's border layout sizes a side slot at its MinSize, so a
	// wrapping name in the left slot would collapse to a 16px column and wrap
	// down the row.
	objects := []fyne.CanvasObject{
		wrappingLabelWithStyle(svc.Name, fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		wrappingLabel(strings.Join(ports, ", ") + desc),
	}

	statusKey := ""
	if self != "" {
		statusKey = self + "/" + svc.Name
	}
	objects = append(objects, serviceStatusLabel(statusKey, svcStatus))
	objects = append(objects, a.serverConfigStatusLabel(svc.Name))

	defaultURL := ""
	if svc.HTTP {
		// Own services are reached locally (this client binds no
		// listener at its own peer IP), so the browser URL is 127.0.0.1.
		// The HBox wrapper keeps the button left-aligned (a VBox would
		// center it in the wide row).
		defaultURL = localServiceURL(svc)
		objects = append(objects, container.NewHBox(a.browserButton(defaultURL)))
	}

	for _, obj := range a.shortcutRowButtons(a.shortcutRefForLocal(svc.Name), svc.Name, svc.Icon, defaultURL) {
		objects = append(objects, obj)
	}

	// Icon-only in the compact layout (as the server rows are), so the name
	// and ports keep the row width a narrow phone can give them.
	editText, removeText := "Edit", "Remove"

	if a.compact {
		editText, removeText = "", ""
	}

	right := []fyne.CanvasObject{
		widget.NewButtonWithIcon(editText, laEditIcon(), func() {
			a.showMyServiceDialog(&svc)
		}),
		widget.NewButtonWithIcon(removeText, laMinusIcon(), func() {
			a.removeMyService(svc.Name)
		}),
	}

	content := stackWith(newWrapStack(5), objects...)

	// Only show an icon the service owner actually uploaded.
	if svc.Icon != "" {
		if img := iconImage(svc.Icon); img != nil {
			return container.NewBorder(nil, nil, img, container.NewCenter(container.NewHBox(right...)), content)
		}
	}

	return container.NewBorder(nil, nil, nil, container.NewCenter(container.NewHBox(right...)), content)
}

// serverConfigStatusLabel renders the server-reported configuration state for
// one of this client's own services.
func (a *App) serverConfigStatusLabel(name string) *widget.Label {
	a.mu.Lock()
	supported := a.serverConfigStatusSupport || a.serviceConfigStatusKnown
	known := a.serviceConfigStatusKnown
	state, ok := a.serviceConfigStates[name]
	a.mu.Unlock()

	text := "Server: status unavailable"
	importance := widget.MediumImportance

	if supported {
		if !known {
			text = "Server: awaiting status"
		} else if !ok {
			text = "Server: not configured"
		} else {
			switch state.State {
			case protocol.ServiceConfigAllowed:
				text = "Server: allowed"
				importance = widget.SuccessImportance
			case protocol.ServiceConfigPending:
				text = "Server: pending approval"
				importance = widget.WarningImportance
			case protocol.ServiceConfigConflict:
				text = "Server: conflict"
				if state.Detail != "" {
					text += " - " + state.Detail
				}
				importance = widget.DangerImportance
			case protocol.ServiceConfigNotConfigured:
				text = "Server: not configured (use Announce services to request it again)"
				importance = widget.WarningImportance
			}
		}
	}

	l := wrappingLabel(text)
	l.Importance = importance

	return l
}

func (a *App) removeMyService(name string) {
	a.mu.Lock()

	next := a.mySvcs[:0]

	for _, s := range a.mySvcs {
		if s.Name != name {
			next = append(next, s)
		}
	}

	a.mySvcs = next

	saveErr := a.services.Save(a.mySvcs)

	a.mu.Unlock()

	if saveErr != nil {
		a.logger.Printf("save services: %v", saveErr)
	}

	a.buildMyServicesList()
	a.announceMyServices()
}

// showMyServiceDialog adds or edits one of this client's services. With
// existing nil it adds. Otherwise it edits that service (its name may be
// changed, which replaces the entry under the new name). The entries validate
// live: Save stays disabled while any field is invalid, and the offending
// input shows its error under the entry (red text + border).
func (a *App) showMyServiceDialog(existing *protocol.Service) *dialog.ConfirmDialog {
	title := "Add my service"

	if existing != nil {
		title = "Edit service"
	}

	nameEntry := widget.NewEntry()

	if existing != nil {
		nameEntry.SetText(existing.Name)
	}

	nameEntry.SetPlaceHolder("webui")
	nameEntry.Validator = nameValidator("name")

	descEntry := widget.NewEntry()

	if existing != nil {
		descEntry.SetText(existing.Description)
	}

	descEntry.SetPlaceHolder("optional description")
	descEntry.Validator = descriptionValidator()

	portsEntry := widget.NewEntry()

	if existing != nil {
		s := make([]string, 0, len(existing.Ports))

		for _, p := range existing.Ports {
			s = append(s, fmt.Sprintf("%d/%s", p.Port, p.Protocol))
		}

		portsEntry.SetText(strings.Join(s, ", "))
	}

	portsEntry.SetPlaceHolder("80/tcp, 53/udp")
	portsEntry.Validator = servicePortsValidator()

	httpCheck := widget.NewCheck("HTTP service", func(bool) {})

	if existing != nil {
		httpCheck.SetChecked(existing.HTTP)
	}

	icon := ""

	if existing != nil {
		icon = existing.Icon
	}

	iconLabel := widget.NewLabel(iconDesc(icon))
	iconChoose := widget.NewButtonWithIcon("Choose icon…", laImageIcon(), func() {
		pickServiceIconFile(a.win, func(path string, err error) {
			if err != nil || path == "" {
				return
			}

			data, err := readIconFile(path)

			if err != nil {
				showErrorModal(a.win, "Service icon", "Could not read image: "+err.Error(), nil)
				return
			}

			pngData, err := config.NormalizeIcon(data)

			if err != nil {
				showErrorModal(a.win, "Service icon", "Invalid image: "+err.Error(), nil)
				return
			}

			icon = base64.StdEncoding.EncodeToString(pngData)
			iconLabel.SetText("set (from " + baseName(path) + ")")
		})
	})
	iconClear := widget.NewButton("Clear", func() {
		icon = ""
		iconLabel.SetText(iconDesc(""))
	})
	iconRow := container.NewHBox(iconChoose, iconClear, iconLabel)

	return showFormDialog(a.win, title, "Save", "Cancel",
		[]*widget.FormItem{
			{Text: "Name", Widget: nameEntry, Required: true,
				HintText: "lowercase letters, digits or dashes"},
			{Text: "Description", Widget: descEntry,
				HintText: "optional. Up to 256 characters"},
			{Text: "Ports", Widget: portsEntry, Required: true,
				// Kept short: a form hint is one non-wrapping canvas.Text, so
				// it must fit the narrow (phone) dialog width.
				HintText: "port/proto, comma separated (80/tcp, 53/udp)"},
			// Marks the service as a web (HTTP) service: the services view
			// then offers a button that opens it in the OS's default browser.
			{Text: "", Widget: httpCheck},
			{Text: "Icon", Widget: iconRow,
				HintText: "optional. Auto-scaled to 512×512"},
		},
		func(confirmed bool) {
			if !confirmed {
				return
			}

			name := strings.ToLower(strings.TrimSpace(nameEntry.Text))

			ports, err := parseServicePorts(portsEntry.Text)

			if err != nil {
				// Defensive: the validators keep Save disabled while the
				// input is invalid, so this only runs on a race.
				portsEntry.Validate()
				return
			}

			svc := protocol.Service{
				Name:        name,
				Description: strings.TrimSpace(descEntry.Text),
				Icon:        icon,
				HTTP:        httpCheck.Checked,
				Ports:       ports,
			}

			a.mu.Lock()

			next := a.mySvcs[:0]

			for _, s := range a.mySvcs {
				// Drop the entry being replaced: the old name (an edit) or
				// the new name (an add over an existing entry).
				if s.Name == name || (existing != nil && s.Name == existing.Name) {
					continue
				}

				next = append(next, s)
			}

			a.mySvcs = append(next, svc)

			saveErr := a.services.Save(a.mySvcs)

			a.mu.Unlock()

			if saveErr != nil {
				a.logger.Printf("save services: %v", saveErr)
			}

			a.buildMyServicesList()

			a.announceMyServices()
		})
}

// localServiceURL builds the browser URL of one of this client's own
// services (reached locally at 127.0.0.1).
func localServiceURL(svc protocol.Service) string {
	return "http://127.0.0.1:" + strconv.Itoa(serviceBrowserPort(svc)) + "/"
}

// pickServiceIconFile opens a file picker for a suggested service icon.
func pickServiceIconFile(win fyne.Window, cb func(path string, err error)) {
	d := dialog.NewFileOpen(func(rc fyne.URIReadCloser, err error) {
		if err != nil {
			cb("", err)
			return
		}

		if rc == nil {
			cb("", nil)
			return
		}

		path := rc.URI().Path()
		_ = rc.Close()
		cb(path, nil)
	}, win)

	d.SetFilter(storage.NewExtensionFileFilter([]string{".png", ".jpg", ".jpeg", ".gif", ".webp"}))
	d.SetTitleText("Choose a service icon image")
	d.Show()
	sizeFilePicker(d, win)
}
