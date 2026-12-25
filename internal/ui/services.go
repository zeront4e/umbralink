//go:build !nogui

package ui

import (
	"encoding/base64"
	"fmt"
	"net"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/platform"
	"github.com/zeront4e/umbralink/internal/protocol"
)

// iconImage decodes a base64 PNG icon into a Fyne canvas object, or nil on
// failure. The image dimensions are validated first (a small compressed PNG
// can otherwise expand to an enormous pixel buffer when Fyne renders it).
func iconImage(b64 string) fyne.CanvasObject {
	data, err := base64.StdEncoding.DecodeString(b64)

	if err != nil || len(data) == 0 || !safeIconData(data) {
		return nil
	}

	return widget.NewIcon(fyne.NewStaticResource("icon", data))
}

// buildServicesTab builds the services tab: the per-member service list
// (filled in when connected). It shows only the OTHER members of the
// network (the server first, then the remaining clients) and the local
// loopback address that reaches each of their services. This client's own
// services live in the "My services" tab.
func (a *App) buildServicesTab() {
	a.servicesBody = newWrapStack(8)

	body, scroll := marginsScroll(a.servicesBody)
	a.servicesScroll = scroll

	a.servicesTab = container.NewBorder(
		container.NewPadded(container.NewVBox(
			widget.NewLabelWithStyle("Services", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
			wrappingLabel("Services exposed by the other members of this network. Each shows the local loopback address that reaches it from this device."),
			widget.NewSeparator(),
		)),
		nil, nil, nil,
		container.NewPadded(body),
	)
}

// rebuildServicesContent renders the per-member service view: one compact
// section per other member of the network (the server first, then the
// remaining clients). This client's own peer is omitted - its services are
// managed in the "My services" tab. UI thread.
func (a *App) rebuildServicesContent(self string, top protocol.Topology, svcStatus map[string]bool) {
	body := a.servicesBody
	if a.servicesScroll != nil {
		off := a.servicesScroll.Offset
		defer func() {
			body.Refresh()
			a.servicesScroll.Refresh()
			a.servicesScroll.ScrollToOffset(off)
		}()
	}
	body.Objects = nil

	a.mu.Lock()

	connected := a.cl != nil

	a.mu.Unlock()

	if !connected {
		stackAdd(body, widget.NewLabelWithStyle("Not connected", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}))
		stackAdd(body, wrappingLabel("Connect to a server on the Servers tab to see the services the other members of the network expose."))

		return
	}

	// Order peers: the server first, then the remaining peers.
	ordered := make([]protocol.Peer, 0, len(top.Peers))

	for _, p := range top.Peers {
		if p.IsServer {
			ordered = append([]protocol.Peer{p}, ordered...)
		}
	}

	for _, p := range top.Peers {
		if !p.IsServer {
			ordered = append(ordered, p)
		}
	}

	added := 0

	for _, peer := range ordered {
		if peer.ID == self {
			continue
		}

		if added > 0 {
			stackAdd(body, widget.NewSeparator())
		}

		added++
		stackAdd(body, a.peerHeader(peer))

		if !peer.Online {
			stackAdd(body, widget.NewLabel("(offline - no services reachable)"))
			continue
		}

		if len(peer.Services) == 0 {
			stackAdd(body, widget.NewLabel("(no services)"))
			continue
		}

		for _, svc := range peer.Services {
			stackAdd(body, a.serviceRow(peer, svc, svcStatus, self))
		}
	}

	if added == 0 {
		stackAdd(body, wrappingLabel("No other members on this network yet."))
	}
}

// serviceRow renders one service of one member compactly: one line of icon +
// local address + service name + reachability status, with a browser button
// below it for HTTP services. self is this client's own peer ID (own
// services are opened locally, since this client binds no listener at its
// own peer IP).
func (a *App) serviceRow(peer protocol.Peer, svc protocol.Service, svcStatus map[string]bool, self string) fyne.CanvasObject {
	ports := make([]string, 0, len(svc.Ports))

	for _, p := range svc.Ports {
		ports = append(ports, fmt.Sprintf("%s:%d/%s", peer.LocalIP, p.Port, p.Protocol))
	}

	// Lead with the service name in bold. Addresses and description stay
	// regular text below it so the name reads as the heading, not as a suffix
	// of the address line (and not smaller than the action buttons).
	objects := []fyne.CanvasObject{
		wrappingLabelWithStyle(svc.Name, fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		wrappingLabel(strings.Join(ports, ", ")),
	}
	if svc.Description != "" {
		objects = append(objects, wrappingLabel(svc.Description))
	}

	// A status label is more useful than a wordless icon and leaves the row's
	// width to the service text and actions.
	objects = append(objects, serviceStatusLabel(peer.ID+"/"+svc.Name, svcStatus))

	if svc.HTTP {
		// An HTTP service gets a browser button (a globe icon) that opens
		// it in the OS's default web browser. The HBox wrapper keeps it
		// left-aligned (a VBox would center it in the wide row). The button
		// is only built for a loopback peer address: the address comes from
		// the topology the server sends, and pointing the OS browser at an
		// arbitrary (non-loopback) host would open attacker-chosen URLs -
		// a row whose address fails the check renders its text without a
		// button.
		if url, ok := peerServiceURL(peer, svc, self); ok {
			objects = append(objects, container.NewHBox(a.browserButton(url)))
		}
	}

	notifLabel := "Notifications"
	notifIcon := laVolumeUpIcon()

	if a.serviceNotificationMuted(peer.ID, svc.Name) {
		notifLabel = "Muted"
		notifIcon = laVolumeMuteIcon()
	}

	notifBtn := widget.NewButtonWithIcon(notifLabel, notifIcon, func() {
		a.showServiceNotificationsDialog(peer.ID, svc.Name)
	})
	notifBtn.Importance = widget.LowImportance
	objects = append(objects, container.NewHBox(notifBtn))

	for _, obj := range a.shortcutRowButtons(a.shortcutRefForPeer(peer, svc.Name), svc.Name, svc.Icon, shortcutDefaultURL(peer, svc, self)) {
		objects = append(objects, obj)
	}

	content := stackWith(newWrapStack(5), objects...)

	// Only show an icon the service owner actually uploaded. The old default
	// cog was visual noise and stole width from every row.
	if svc.Icon != "" {
		if img := iconImage(svc.Icon); img != nil {
			return container.NewBorder(nil, nil, img, nil, content)
		}
	}

	return content
}

// serviceStatusLabel renders a service's reachability as text, colouring the
// state in the theme's success/error colours. Unknown (no report yet, e.g. a
// UDP-only service) stays neutral.
func serviceStatusLabel(key string, svcStatus map[string]bool) *widget.Label {
	text := "Status: unknown"
	importance := widget.MediumImportance

	if reachable, ok := svcStatus[key]; ok {
		if reachable {
			text = "Status: online"
			importance = widget.SuccessImportance
		} else {
			text = "Status: offline"
			importance = widget.DangerImportance
		}
	}

	l := wrappingLabel(text)
	l.Importance = importance

	return l
}

// browserButton is the "open in browser" button (a web/internet globe icon)
// shown for an HTTP service.
func (a *App) browserButton(url string) *widget.Button {
	btn := widget.NewButtonWithIcon("Open in browser", laGlobeIcon(), func() {
		a.openServiceURL(url)
	})

	btn.Importance = widget.LowImportance

	return btn
}

// openServiceURL opens url in the OS's default web browser. The platform
// launch runs off the UI goroutine (it can take a moment, e.g. while the
// browser is started). On success the status bar returns to the usual
// session status, on failure it explains why.
func (a *App) openServiceURL(url string) {
	a.setBars("Opening " + url + " in your browser…")

	go func() {
		err := platform.OpenURL(url)

		if err != nil {
			a.logger.Printf("open browser: %v", err)
			a.setBars("Could not open browser: " + err.Error())
			return
		}

		fyne.Do(a.updateStatusBar)
	}()
}

// loopbackURLHost reports whether host is a 127.0.0.0/8 loopback address
// that is safe for a server-advertised peer: the host-localhost ranges
// 127.0.0.0/24 and 127.0.1.0/24 are excluded, matching the listener guard.
func loopbackURLHost(host string) bool {
	ip := net.ParseIP(host)

	if ip == nil {
		return false
	}

	v4 := ip.To4()

	if v4 == nil || v4[0] != 127 {
		return false
	}

	if v4.String() != host {
		return false
	}

	if v4[1] == 0 && (v4[2] == 0 || v4[2] == 1) {
		return false
	}

	return true
}

// peerServiceURL builds the browser URL of an HTTP service as seen from this
// client: the service's browser port on the peer's local loopback IP. Own
// services are an exception - this client binds no listener at its own peer
// IP, so they are reached on 127.0.0.1. ok is false when the peer's address
// is not a safe mesh loopback IP or the port is invalid. The caller then omits
// the browser button entirely (the service row still shows its address text).
func peerServiceURL(peer protocol.Peer, svc protocol.Service, self string) (string, bool) {
	port := serviceBrowserPort(svc)

	if port < 1 || port > 65535 {
		return "", false
	}

	if peer.ID == self {
		return "http://127.0.0.1:" + strconv.Itoa(port) + "/", true
	}

	host := peer.LocalIP

	if !loopbackURLHost(host) {
		return "", false
	}

	return "http://" + host + ":" + strconv.Itoa(port) + "/", true
}

// serviceBrowserPort returns the port a browser should open for a service:
// the first TCP port, falling back to the first port of any protocol (80
// when the service has no ports at all).
func serviceBrowserPort(svc protocol.Service) int {
	for _, p := range svc.Ports {
		if strings.EqualFold(p.Protocol, "tcp") {
			return p.Port
		}
	}

	if len(svc.Ports) > 0 {
		return svc.Ports[0].Port
	}

	return 80
}
