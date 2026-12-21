//go:build !nogui

package ui

import (
	"errors"
	"fmt"
	"image/color"
	"os"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/keepalive"
	"github.com/zeront4e/umbralink/internal/platform"
	"github.com/zeront4e/umbralink/internal/protocol"
)

// buildServersTab builds the saved-servers tab: a list of servers with
// connect/edit/delete actions, plus QR-code import.
func (a *App) buildServersTab() {
	// The header buttons keep their text in the wide layout and drop to
	// icon-only in the compact (phone) layout (see applyCompact).
	addBtn := widget.NewButtonWithIcon("Add server", laPlusIcon(), func() {
		a.showServerDialog(nil)
	})
	a.serversAddBtn = addBtn

	qrBtn := widget.NewButtonWithIcon("Import QR", laQRCodeIcon(), func() {
		a.showQRImportDialog()
	})
	a.serversQRBtn = qrBtn

	header := container.NewBorder(nil, nil,
		widget.NewLabelWithStyle("Saved servers", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		container.NewHBox(addBtn, qrBtn),
	)

	a.serversList = widget.NewList(
		func() int {
			a.mu.Lock()
			defer a.mu.Unlock()
			return len(a.entries)
		},
		func() fyne.CanvasObject {
			// The list re-creates this template (and measures it for its
			// minimum width) on every refresh, so it must match the current
			// layout: icon-only action buttons and the tighter card inset in
			// the compact (phone) layout — otherwise the full text would
			// keep the window's minimum width wide even on a phone screen.
			r := newServerRow(a.rowCardInset(), a.rowActionsPad())

			r.conn.SetText(a.rowButtonText("Connect"))
			r.edit.SetText(a.rowButtonText("Edit"))
			r.del.SetText(a.rowButtonText("Delete"))

			return r
		},
		func(id int, obj fyne.CanvasObject) {
			a.mu.Lock()

			if id >= len(a.entries) {
				a.mu.Unlock()
				return
			}

			e := a.entries[id]

			connected := a.connected != nil && a.connected.ID == e.ID
			reconnecting := connected && a.reconnecting
			// Busy while a session is active, in progress, or being
			// re-established: only one server can ever be connected, so the
			// other rows' Connect buttons must stay disabled.
			anyConn := a.cl != nil || a.connecting || a.reconnecting

			a.mu.Unlock()

			a.applyServerRow(obj.(*serverRow), e, id, connected, anyConn, reconnecting)
		},
	)

	a.serversList.HideSeparators = true

	a.serversList.OnSelected = func(lid widget.ListItemID) {
		a.mu.Lock()
		a.selIdx = int(lid)
		a.mu.Unlock()
	}

	// The tab content only carries the theme padding, so the cards would run
	// nearly edge-to-edge; fixed side insets give them visible margin.
	a.serversTab = container.NewBorder(header, nil, sideSpacer(12), sideSpacer(12),
		container.NewPadded(a.serversList))
}

// spacerRect is a fixed-size transparent spacer used as a border-layout slot
// to inset its contents by a set amount (left/right use the width,
// top/bottom the height).
func spacerRect(w, h float32) fyne.CanvasObject {
	r := canvas.NewRectangle(color.Transparent)

	r.SetMinSize(fyne.NewSize(w, h))

	return r
}

// sideSpacer is a fixed-width transparent spacer used as the left/right slots
// of a border layout to inset its contents.
func sideSpacer(width float32) fyne.CanvasObject {
	return spacerRect(width, 1)
}

// serverRow is one saved-server card: a rounded translucent surface (visible
// at rest, not just on hover) holding the icon, name/host text, the
// connection state, and the per-card action buttons.
//
// It must be a real fyne.Widget (embedding widget.BaseWidget with a
// CreateRenderer), not a bare struct embedding *fyne.Container: the canvas
// tree-walker only descends into *fyne.Container and fyne.Widget nodes, so a
// custom embedding struct is skipped and its contents are never drawn.
type serverRow struct {
	widget.BaseWidget
	bg      *canvas.Rectangle
	icon    *canvas.Image
	name    *widget.Label
	sub     *widget.Label
	state   *widget.Label
	conn    *widget.Button
	edit    *widget.Button
	del     *widget.Button
	content *fyne.Container
	// inset is the card's content inset as created (applied on all four
	// sides of the card's border layout, see newServerRow; the compact/wide
	// inset can change later, but this row keeps the one it was built
	// with) and actions the state + button box. applyServerRow needs both
	// to measure the row's required height.
	inset   float32
	actions *fyne.Container
}

func (r *serverRow) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(r.content)
}

// rowCardInset is the inset of the content inside a server card (applied on
// all four sides of the card's border layout, see newServerRow): tighter in
// the compact (phone) layout so the row's minimum width stays within a
// narrow screen.
func (a *App) rowCardInset() float32 {
	if a.compact {
		return 8
	}

	return 16
}

// rowActionsPad is the padding inside the server-row action box (state +
// connect/edit/delete buttons): tighter in the compact (phone) layout so the
// row's minimum width stays within the narrowest phone card.
func (a *App) rowActionsPad() float32 {
	if a.compact {
		return 4
	}

	return 8
}

// rowIconWidth is the fixed size of the server icon in the card's header
// line (see newServerRow).
const rowIconWidth float32 = 32

// wrappedLabelHeight measures how many lines a word-wrapped label needs for
// text at width and returns the resulting height. A wrapping label's MinSize
// only reports a single line (its width may shrink to the longest word), so
// the height the wrapped text actually occupies must be measured at the
// width the label will be laid out at.
func wrappedLabelHeight(text string, width float32, style fyne.TextStyle) float32 {
	if width <= 0 {
		return 0
	}

	l := widget.NewLabelWithStyle(text, fyne.TextAlignLeading, style)

	l.Wrapping = fyne.TextWrapWord
	l.Resize(fyne.NewSize(width, 1000))
	l.Refresh()

	return l.MinSize().Height
}

func newServerRow(inset, actionsPad float32) *serverRow {
	bg := canvas.NewRectangle(color.NRGBA{})
	bg.CornerRadius = 4
	bg.StrokeWidth = 1

	icon := canvas.NewImageFromResource(appIcon())
	icon.SetMinSize(fyne.NewSize(rowIconWidth, rowIconWidth))
	// The border layout resizes the left object to the full card height;
	// without this the 32x32 art would stretch vertically.
	icon.FillMode = canvas.ImageFillContain

	// The name and the host:port line wrap, so a long name or a long address
	// (with its "(cert pinned)" / "(verification off)" badge) reflows within
	// the card instead of pinning the row's minimum width.
	name := wrappingLabelWithStyle("name", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	sub := wrappingLabel("host:port")

	state := widget.NewLabel("")

	conn := widget.NewButtonWithIcon("Connect", laPlayIcon(), nil)
	conn.Importance = widget.HighImportance

	edit := widget.NewButtonWithIcon("Edit", laEditIcon(), nil)
	del := widget.NewButtonWithIcon("Delete", laTrashIcon(), nil)

	// The border layout hands the right slot the full card height, and a box
	// layout stretches its children to whatever height it is given. Centering
	// a padded HBox keeps the buttons at their natural height, spaced, and
	// vertically centered. The compact (phone) layout tightens the padding
	// so state + three buttons fit the narrow card (see rowActionsPad).
	actions := container.New(layout.NewCustomPaddedHBoxLayout(actionsPad), state, conn, edit, del)

	// The card is a stack of three lines: a header (icon on the left, the
	// action buttons on the right), the name, and the host:port line. The
	// name and the address each span the card's full width — neither sits in
	// the column between the icon and the buttons. A name or an address is
	// one or more unbroken tokens, so squeezing them into that narrow column
	// broke them mid-word every few characters on a phone; full width keeps a
	// normal one on a single line and a long one wrapping only at the card
	// edge.
	top := container.NewBorder(nil, nil, icon,
		container.NewCenter(actions),
		nil)

	inner := container.NewVBox(top, name, sub)

	// The card surface (bg) fills the padded stack, so give the row's
	// contents fixed insets for the padding inside the card (see
	// rowCardInset): the card inset on the left/right AND the same inset on
	// the top/bottom. Without the vertical insets the content stack spans
	// the whole surface — the header line (icon, name, buttons) starts
	// flush with the surface's top edge, so the action buttons hug the top
	// of the card.
	body := container.NewBorder(spacerRect(1, inset), spacerRect(1, inset),
		sideSpacer(inset), sideSpacer(inset), inner)

	// The padded wrapper gives the cards breathing room inside the list
	// (widget.List has no row-spacing of its own).
	r := &serverRow{
		bg:      bg,
		icon:    icon,
		name:    name,
		sub:     sub,
		state:   state,
		conn:    conn,
		edit:    edit,
		del:     del,
		inset:   inset,
		actions: actions,
	}

	r.content = container.NewPadded(container.NewStack(bg, body))
	r.ExtendBaseWidget(r)

	return r
}

// cardNeutrals resolves the server-card surface colors from the active Prism
// theme (with neutral fallbacks for tests that build an App without one).
func (a *App) cardNeutrals() (fill, border, shadow color.NRGBA) {
	if a.prism != nil {
		n := a.prism.nd()

		return n.card, n.border, n.shadow
	}

	return color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0x14},
		color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0x2a},
		color.NRGBA{R: 0x00, G: 0x00, B: 0x00, A: 0x40}
}

// applyServerRow renders one entry into the row and sets the action-button
// states. connected means this entry is the active session; anyConn means a
// session to some entry is active or being established; reconnecting means
// the active session was lost and is being re-established. UI thread.
func (a *App) applyServerRow(r *serverRow, e client.ServerEntry, id int, connected, anyConn, reconnecting bool) {
	fill, border, shadow := a.cardNeutrals()

	r.bg.FillColor = fill
	r.bg.StrokeColor = border
	// Soft ambient shadow. In the GL shader the solid core is
	// card+Spread−Blur/2 and a full-strength color there renders as a hard
	// dark band at the card edge, so keep the color faint (theme token) and
	// the blur wide.
	r.bg.Shadow = canvas.Shadow{
		Color:      shadow,
		Offset:     fyne.NewPos(0, 3),
		Spread:     2,
		BlurRadius: 14,
		Variant:    canvas.DropShadow,
	}
	r.bg.Refresh()

	r.icon.Resource = serverIcon(e)
	r.icon.Refresh()
	r.name.SetText(e.Name)
	r.sub.SetText(e.Addr() + serverBadge(e))

	// In the compact (phone) layout the action buttons are icon-only and the
	// state is the bare dot (the stop button already marks the row as
	// active): "● connected" plus three buttons would not fit the card at
	// 320px, and the overflow would push the text off the card's edge.
	if connected {
		switch {
		case reconnecting && a.compact:
			r.state.SetText("○")
		case reconnecting:
			r.state.SetText("● reconnecting…")
		case a.compact:
			r.state.SetText("●")
		default:
			r.state.SetText("● connected")
		}

		r.state.Importance = widget.SuccessImportance
		if reconnecting {
			r.state.Importance = widget.WarningImportance
		}

		// An empty label still claims a slot in the action box (the box layout
		// sizes it at its min width), so it must be hidden, not just emptied,
		// to keep the card's minimum narrow on a phone.
		r.state.Show()

		// The stop button also cancels an in-progress reconnect: it ends the
		// session for good (no automatic retry) until the user connects again.
		r.conn.SetText(a.rowButtonText("Disconnect"))
		r.conn.SetIcon(laStopIcon())
		r.conn.Importance = widget.MediumImportance
		r.conn.OnTapped = a.disconnect
		r.conn.Enable()
	} else {
		r.state.SetText("")
		r.state.Hide()

		r.conn.SetText(a.rowButtonText("Connect"))
		r.conn.SetIcon(laPlayIcon())
		r.conn.Importance = widget.HighImportance
		r.conn.OnTapped = func() { a.connectEntry(id) }

		if anyConn {
			// connect() is a no-op while a session exists, so make that
			// explicit rather than swallowing the tap.
			r.conn.Disable()
		} else {
			r.conn.Enable()
		}
	}

	r.edit.SetText(a.rowButtonText("Edit"))
	r.edit.OnTapped = func() { a.editEntry(e) }

	if connected {
		r.edit.Disable() // the entry is in use while connected
	} else {
		r.edit.Enable()
	}

	r.del.SetText(a.rowButtonText("Delete"))
	r.del.OnTapped = func() { a.deleteEntry(e) }

	if connected {
		r.del.Disable()
	} else {
		r.del.Enable()
	}

	// The list's row height is the template's single-line height, but the
	// name and the host:port line wrap (see newServerRow): at a narrow
	// (phone) card width a long name or address needs two or more lines and
	// the overflow ran past the card's bottom edge. The card is a VBox of
	// three lines (header, name, address), the name and address span the
	// card's full inner width, so measure each at the card's real width and
	// grow the row to fit them. The card geometry the layouts produce: the
	// padded wrapper insets the card by pad on all sides, ALL FOUR
	// card-inset sides of the border layout reserve inset+pad (the
	// top/bottom ones are what keep the buttons clear of the surface's top
	// edge), and each of the two VBox gaps is pad. The height is
	// deterministic for a row's width and content, so the refresh this
	// triggers re-applies the same value and cannot oscillate. Only for rows
	// laid out in the list: a standalone (test) row has no width yet and no
	// list to grow.
	if a.serversList != nil && r.Size().Width > 0 {
		pad := theme.Padding()

		innerW := r.Size().Width - 4*pad - 2*r.inset

		actionsMin := r.actions.MinSize()

		topH := max(rowIconWidth, actionsMin.Height)

		nameH := wrappedLabelHeight(e.Name,
			innerW, fyne.TextStyle{Bold: true})

		subH := wrappedLabelHeight(e.Addr()+serverBadge(e),
			innerW, fyne.TextStyle{})

		a.serversList.SetItemHeight(widget.ListItemID(id), 6*pad+2*r.inset+topH+nameH+subH)
	}

	// The button texts and insets above change the row's children's minimum
	// sizes, but a widget.List keeps an already-shown row at its current size
	// and Fyne only re-runs a layout when a widget's SIZE changes — so without
	// this the border/box layouts inside the card keep their stale geometry
	// after a wide→compact switch (or a state change): the action box keeps
	// its old wide width and the name's width (size − left − right) goes
	// negative, i.e. the name and icon vanish. Nudging the row a pixel and
	// back forces the layout pass at the correct size.
	sz := r.Size()

	r.Resize(fyne.NewSize(sz.Width+1, sz.Height))

	r.Resize(sz)
}

// rowButtonText returns the label text for a server-row action button in the
// current layout: empty (icon-only) in the compact (phone) layout so the row
// fits a narrow width, the full text otherwise.
func (a *App) rowButtonText(text string) string {
	if a.compact {
		return ""
	}

	return text
}

// connectEntry selects the given entry and connects to it. UI thread.
func (a *App) connectEntry(id int) {
	a.mu.Lock()
	a.selIdx = id
	a.mu.Unlock()
	a.connect()
}

// editEntry opens the server form for the given entry. UI thread.
func (a *App) editEntry(e client.ServerEntry) {
	a.showServerDialog(&e)
}

// deleteEntry removes the given entry (with confirmation). UI thread.
func (a *App) deleteEntry(e client.ServerEntry) {
	dialog.NewConfirm("Delete server",
		"Remove "+e.Name+" ("+e.Addr()+") from the server list?",
		func(ok bool) {
			if !ok {
				return
			}

			a.mu.Lock()

			for i := range a.entries {
				if a.entries[i].ID == e.ID {
					a.entries = append(a.entries[:i], a.entries[i+1:]...)

					if a.selIdx > i {
						a.selIdx--
					}

					if a.selIdx >= len(a.entries) {
						a.selIdx = len(a.entries) - 1
					}

					break
				}
			}

			saveErr := a.servers.Save(a.entries)

			a.mu.Unlock()

			if saveErr != nil {
				a.logger.Printf("save servers: %v", saveErr)
			}

			a.refreshServersList()
		}, a.win).Show()
}

// serverBadge renders a short note for special entries (insecure/pinned).
func serverBadge(e client.ServerEntry) string {
	switch {
	case e.Insecure:
		return "  (verification off)"
	case e.Pin != "":
		return "  (cert pinned)"
	}
	return ""
}

// serverModeManual and serverModeURL are the two configuration modes of the
// server dialog: fill in every field by hand, or parse the host, port, and
// path from a pasted server URL.
const (
	serverModeManual = "Manual"
	serverModeURL    = "From URL"
)

// showServerDialog opens the add-or-edit server flow. Adding goes in two
// steps: a small first modal asks how the server address should be entered
// (the Manual / From URL buttons plus the dialog's own Cancel), and the
// chosen mode opens the matching form as the second modal (showServerForm).
// Editing skips the picker and opens the manual form directly (titled "Edit
// server") — the entry already has host, port, and path to edit in place.
// The mode is asked up front instead of being switched inside the form: a
// mode switch in the dialog header misbehaved on phone screens (the extra
// header row pushed the form's rows out of view and the popup overshot the
// canvas), while both forms are plain showFormDialogs, which render
// identically to every other form dialog.
func (a *App) showServerDialog(entry *client.ServerEntry) {
	if entry != nil {
		a.showServerForm(entry, serverModeManual)

		return
	}

	// The mode buttons close the picker before opening the form; the
	// variable is assigned after the buttons exist, but a tap can only
	// happen once the picker is shown, by which point it is set.
	var picker *dialog.CustomDialog

	manualBtn := widget.NewButtonWithIcon("Manual", laEditIcon(), func() {
		picker.Hide()

		a.showServerForm(entry, serverModeManual)
	})

	urlBtn := widget.NewButtonWithIcon("From URL", laCopyIcon(), func() {
		picker.Hide()

		a.showServerForm(entry, serverModeURL)
	})

	picker = dialog.NewCustom("Add server", "Cancel",
		container.NewVBox(manualBtn, urlBtn), a.win)

	// The content's own minimum width is just the widest button, so size the
	// popup to the same width as the form dialogs it leads to (the height
	// stays at its small natural size).
	picker.Resize(fyne.NewSize(dialogWidth(a.win), picker.MinSize().Height))

	picker.Show()
}

// showServerForm opens the server form in the given mode: Manual (the
// name/host/port/path fields) or From URL (a single URL field parsed into
// host, port, and path, pre-filled from the existing entry, with the name
// defaulting to the host). entry==nil adds. The entries validate live: Save
// stays disabled while any field is invalid, and the offending input shows
// its error under the entry (red text + border).
func (a *App) showServerForm(entry *client.ServerEntry, mode string) *dialog.ConfirmDialog {
	e := entry

	if e == nil {
		e = &client.ServerEntry{ID: client.NewServerID(), Port: protocol.DefaultPort}
	}

	nameEntry := widget.NewEntry()
	nameEntry.SetText(e.Name)
	nameEntry.SetPlaceHolder("My server")

	descEntry := widget.NewEntry()
	descEntry.SetText(e.Description)
	descEntry.SetPlaceHolder("optional description")

	pinEntry := widget.NewEntry()
	pinEntry.SetText(e.Pin)
	pinEntry.SetPlaceHolder("optional: base64 SHA-256 leaf certificate pin")
	pinEntry.Validator = pinValidator()

	iconLabel := widget.NewLabel(iconDesc(e.Icon))

	iconBtn := widget.NewButtonWithIcon("Choose image…", laImageIcon(), func() {
		pickImageFile(a.win, func(path string, err error) {
			if err != nil || path == "" {
				return
			}

			data, err := readIconFile(path)

			if err != nil {
				dialogShowInfo(a.win, "Icon", "Could not read image: "+err.Error())
				return
			}

			e.Icon = string(data)

			iconLabel.SetText("set (from " + baseName(path) + ")")
		})
	})

	// The hints are kept short: the form's hint is a single canvas.Text that
	// does not wrap, so it must fit the narrow (phone) dialog width.
	iconRow := container.NewHBox(iconBtn, iconLabel)

	// extract pulls the host, port, and path out of the mode's own fields
	// (false when the URL does not parse — defensive, the field validated
	// before the tap).
	var host, path string

	port := protocol.DefaultPort

	extract := func() bool { return true }

	var items []*widget.FormItem

	if mode == serverModeURL {
		urlEntry := widget.NewEntry()
		urlEntry.SetText(serverURLFromFields(e.Host, e.Port, e.Path))
		urlEntry.SetPlaceHolder("https://host[:port]/path")
		urlEntry.Validator = serverURLValidator()

		// The name is optional in this mode: an empty label defaults to the
		// host (no validator on the entry, required marker off).
		items = []*widget.FormItem{
			{Text: "Server URL", Widget: urlEntry, Required: true,
				HintText: "e.g. https://host:port/path"},
			{Text: "Name", Widget: nameEntry,
				HintText: "optional, defaults to the host"},
			{Text: "Description", Widget: descEntry,
				HintText: "optional"},
			{Text: "Certificate pin", Widget: pinEntry,
				HintText: "base64 SHA-256 of the leaf cert; empty = verify"},
			{Text: "Icon", Widget: iconRow},
		}

		extract = func() bool {
			h, p, pa, err := client.ParseServerURL(urlEntry.Text)

			if err != nil {
				return false
			}

			host, port, path = h, p, pa

			if port == 0 {
				port = protocol.DefaultPort
			}

			return true
		}
	} else {
		nameEntry.Validator = requiredValidator("name")

		hostEntry := widget.NewEntry()
		hostEntry.SetText(e.Host)
		hostEntry.SetPlaceHolder("vpn.example.org or 192.168.1.10")
		hostEntry.Validator = hostValidator("host")

		portEntry := widget.NewEntry()
		portEntry.SetText(fmt.Sprint(e.Port))
		portEntry.SetPlaceHolder(fmt.Sprint(protocol.DefaultPort))
		portEntry.Validator = portValidator()

		pathEntry := widget.NewEntry()
		pathEntry.SetText(e.Path)
		pathEntry.SetPlaceHolder(protocol.DefaultPath + " (or the join path)")
		pathEntry.Validator = pathValidator()

		items = []*widget.FormItem{
			{Text: "Name", Widget: nameEntry, Required: true,
				HintText: "a label for this server (shown in the list)"},
			{Text: "Host (name or IP)", Widget: hostEntry, Required: true,
				HintText: "domain name or IP address"},
			{Text: "Port", Widget: portEntry,
				HintText: "leave empty for the default " + fmt.Sprint(protocol.DefaultPort)},
			{Text: "Path", Widget: pathEntry,
				HintText: "default or the join path (" + protocol.DefaultPath + "/token)"},
			{Text: "Description", Widget: descEntry,
				HintText: "optional"},
			{Text: "Certificate pin", Widget: pinEntry,
				HintText: "base64 SHA-256 of the leaf cert; empty = verify"},
			{Text: "Icon", Widget: iconRow},
		}

		extract = func() bool {
			if p := strings.TrimSpace(portEntry.Text); p != "" {
				if n, err := strconv.Atoi(p); err == nil && n >= 1 && n <= 65535 {
					port = n
				}
			}

			host = strings.TrimSpace(hostEntry.Text)
			path = strings.TrimSpace(pathEntry.Text)

			return true
		}
	}

	// Add vs. edit: the same manual form, different title.
	title := "Add server"

	if entry != nil {
		title = "Edit server"
	}

	return showFormDialog(a.win, title, "Save", "Cancel", items,
		func(confirmed bool) {
			if !confirmed {
				return
			}

			if !extract() {
				return
			}

			name := strings.TrimSpace(nameEntry.Text)

			if name == "" {
				name = host
			}

			e.Name = name
			e.Host = host
			e.Port = port
			e.Path = path
			e.Description = strings.TrimSpace(descEntry.Text)
			e.Pin = strings.TrimSpace(pinEntry.Text)

			a.mu.Lock()

			if entry == nil {
				a.entries = append(a.entries, *e)
			} else {
				for i := range a.entries {
					if a.entries[i].ID == e.ID {
						a.entries[i] = *e
						break
					}
				}
			}

			saveErr := a.servers.Save(a.entries)

			a.mu.Unlock()

			if saveErr != nil {
				a.logger.Printf("save servers: %v", saveErr)
			}

			a.refreshServersList()
		})
}

// serverURLFromFields renders a saved server's host, port, and path as a URL
// for the "From URL" form (empty when the host is empty), so an existing
// server opens pre-filled. A missing or default port is left out of the
// rendered URL (a missing port means the default), and an IPv6 host is
// bracketed.
func serverURLFromFields(host string, port int, path string) string {
	host = strings.TrimSpace(host)

	if host == "" {
		return ""
	}

	if strings.Contains(host, ":") {
		// IPv6 must be bracketed in a URL.
		return "https://[" + host + "]" + serverURLPortPath(port, path)
	}

	return "https://" + host + serverURLPortPath(port, path)
}

// serverURLPortPath renders the port (absent when missing or default) and
// path (leading slash added) tail of a server URL.
func serverURLPortPath(port int, path string) string {
	var tail string

	if port > 0 && port != protocol.DefaultPort {
		tail = ":" + fmt.Sprint(port)
	}

	if p := strings.TrimSpace(path); p != "" {
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}

		tail += p
	}

	return tail
}

// showQRImportDialog lets the user import a server via a QR code: pasted
// text, an image file upload, or (when supported) the device camera. The
// "Use pasted text" button tracks the input (disabled while it is empty) and
// a failed parse reports its error inline under the entry.
func (a *App) showQRImportDialog() {
	textEntry := widget.NewMultiLineEntry()
	// Kept short: the placeholder is single-line and clips at the entry's
	// right edge on the narrow (phone) dialog width.
	textEntry.SetPlaceHolder("paste QR payload (JSON or host[:port])")
	textEntry.SetMinRowsVisible(6)

	errLabel := widget.NewLabel("")
	errLabel.Importance = widget.DangerImportance
	errLabel.Hide()

	setError := func(err error) {
		if err == nil {
			errLabel.Hide()
			return
		}

		errLabel.SetText("Invalid QR payload: " + err.Error())
		errLabel.Show()
	}

	useText := widget.NewButton("Use pasted text", func() {
		text := strings.TrimSpace(textEntry.Text)

		if text == "" {
			setError(errors.New("paste a QR payload first"))
			return
		}

		e, err := client.ParseQRServer(text)

		if err != nil {
			setError(err)
			return
		}

		// A QR code is untrusted input: its host and certificate pin get the
		// same format checks the manual form applies before the entry is
		// accepted (a malformed pin would be stored and only fail at connect
		// time).
		if err := validateQRServer(&e); err != nil {
			setError(err)
			return
		}

		setError(nil)

		a.addServerEntry(e)
	})

	// Track the input: enable the button as soon as there is something to
	// parse and clear a stale error while the user re-edits.
	textEntry.OnChanged = func(string) {
		if strings.TrimSpace(textEntry.Text) == "" {
			useText.Disable()
		} else {
			useText.Enable()
		}

		setError(nil)
	}

	useText.Disable() // empty at open

	useFile := widget.NewButtonWithIcon("From image file…", laImageIcon(), func() {
		pickImageFile(a.win, func(path string, err error) {
			if err != nil || path == "" {
				return
			}

			go func() {
				text, err := decodeQRImageFile(path)

				fyne.Do(func() {
					if err != nil {
						dialogShowInfo(a.win, "No QR code found", err.Error())
						return
					}

					a.importQRPayload(text)
				})
			}()
		})
	})

	var camBtn *widget.Button

	if platform.CameraAvailable() {
		camBtn = widget.NewButtonWithIcon("Scan with camera…", laCameraIcon(), func() {
			a.setBars("Waiting for camera capture…")

			go func() {
				// Run the capture on a plain goroutine, NOT fyne.Do: the wait
				// can last up to 120 s, and Fyne's driver goroutine (where
				// fyne.Do runs) is also the one that renders and dispatches
				// input on Android — blocking it freezes the UI and leaves a
				// blank white/black screen the moment the camera app goes
				// away. The JNI bridge is safe from any goroutine (see
				// internal/keepalive).
				path, err := cameraCaptureTemp()

				if err != nil {
					fyne.Do(func() {
						if errors.Is(err, keepalive.ErrCameraCanceled) {
							a.setBars("Camera capture canceled")
							return
						}

						// The launch failure carries a long (capped) detail
						// string; the status bar is one truncated line, so
						// the full error goes into a copyable error modal.
						a.setBars("Camera capture failed — details in the dialog")
						showErrorModal(a.win, "Camera", err.Error(), func() {
							a.setBars("Error copied to the clipboard")
						})
					})
					return
				}

				// The capture is a scratch file; remove it once decoded.
				defer os.Remove(path)

				text, err := decodeQRImageFile(path)

				if err != nil {
					fyne.Do(func() { a.setBars("No QR code in captured image") })
					return
				}

				fyne.Do(func() {
					a.setBars("")
					a.importQRPayload(text)
				})
			}()
		})
	}

	items := []fyne.CanvasObject{
		wrappingLabelWithStyle("Import a umbralink server from a QR code.",
			fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		wrappingLabel("Paste the payload, or decode it from an image (upload or camera)."),
		// The QR's pin is accepted as the server's trust anchor, so say what
		// importing actually does (kept short: it wraps, but a long block
		// would push the buttons off a phone screen).
		wrappingLabel("The QR's certificate pin becomes the trust anchor for this server - import only QRs you received from the server operator."),
		textEntry,
		errLabel,
	}

	// Compact (phone) width: stack the buttons so the row cannot overflow
	// the dialog; otherwise the usual single row.
	buttons := container.NewHBox(useText, useFile)

	if a.compact {
		buttons = container.NewVBox(useText, useFile)
	}

	if camBtn != nil {
		buttons.Add(camBtn)
	}

	items = append(items, buttons)

	// The content (which carries a multi-line entry) lives in a vertical
	// scroll (wrapped shadowless, like the form dialogs) so a short window
	// scrolls the modal instead of clipping it.
	vbox := container.NewVBox(items...)
	scroll := container.NewVScroll(vbox)

	d := dialog.NewCustom("Import server (QR code)", "Close", shadowlessScroll(scroll), a.win)

	fitDialogToCanvas(a.win, d, scroll, vbox.MinSize().Height)

	d.Show()
}

// importQRPayload parses a QR payload and adds the server. UI thread.
func (a *App) importQRPayload(text string) {
	e, err := client.ParseQRServer(text)

	if err != nil {
		dialogShowInfo(a.win, "Invalid QR payload", err.Error())
		return
	}

	if err := validateQRServer(&e); err != nil {
		dialogShowInfo(a.win, "Invalid QR payload", err.Error())
		return
	}

	a.addServerEntry(e)

	dialogShowInfo(a.win, "Server imported", "Added "+e.Name+" ("+e.Addr()+") to the server list.")
}

// validateQRServer applies the same host and certificate-pin checks the
// manual server form uses to a server read from a QR code. A QR is an
// untrusted input and its pin becomes the entry's trust anchor — the pin is
// what authenticates the server at connect time — so both must be well
// formed before the entry is accepted into the saved list. The fields are
// trimmed first (the manual form trims on save; untrimmed QR values would be
// stored and fail to compare at connect time).
func validateQRServer(e *client.ServerEntry) error {
	e.Host = strings.TrimSpace(e.Host)
	e.Pin = strings.TrimSpace(e.Pin)

	if err := hostValidator("host")(e.Host); err != nil {
		return fmt.Errorf("QR host: %w", err)
	}

	if err := pinValidator()(e.Pin); err != nil {
		return fmt.Errorf("QR certificate pin: %w", err)
	}

	return nil
}

// addServerEntry appends a server (skipping exact host:port duplicates).
func (a *App) addServerEntry(e client.ServerEntry) {
	a.mu.Lock()

	for _, existing := range a.entries {
		if existing.Host == e.Host && existing.EffectivePort() == e.EffectivePort() {
			a.mu.Unlock()
			dialogShowInfo(a.win, "Already in list",
				e.Host+":"+fmt.Sprint(e.EffectivePort())+" is already saved as "+existing.Name+".")
			return
		}
	}

	a.entries = append(a.entries, e)

	saveErr := a.servers.Save(a.entries)

	a.selIdx = len(a.entries) - 1

	a.mu.Unlock()

	if saveErr != nil {
		a.logger.Printf("save servers: %v", saveErr)
	}

	a.refreshServersList()
}
