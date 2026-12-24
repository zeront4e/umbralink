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
	"fyne.io/fyne/v2/theme"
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
	a.servicesBody = container.NewVBox()

	a.servicesTab = container.NewBorder(
		container.NewPadded(container.NewVBox(
			widget.NewLabelWithStyle("Services", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
			wrappingLabel("Services exposed by the other members of this network. Each shows the local loopback address that reaches it from this device."),
			widget.NewSeparator(),
		)),
		nil, nil, nil,
		container.NewPadded(marginsScroll(a.servicesBody)),
	)
}

// rebuildServicesContent renders the per-member service view: one compact
// section per other member of the network (the server first, then the
// remaining clients). This client's own peer is omitted - its services are
// managed in the "My services" tab. UI thread.
func (a *App) rebuildServicesContent(self string, top protocol.Topology, svcStatus map[string]bool) {
	body := a.servicesBody
	body.Objects = nil

	a.mu.Lock()

	connected := a.cl != nil

	a.mu.Unlock()

	if !connected {
		body.Add(widget.NewLabelWithStyle("Not connected", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}))
		body.Add(wrappingLabel("Connect to a server on the Servers tab to see the services the other members of the network expose."))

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
			body.Add(widget.NewSeparator())
		}

		added++
		body.Add(a.peerHeader(peer))

		if !peer.Online {
			body.Add(widget.NewLabel("(offline - no services reachable)"))
			continue
		}

		if len(peer.Services) == 0 {
			body.Add(widget.NewLabel("(no services)"))
			continue
		}

		for _, svc := range peer.Services {
			body.Add(a.serviceRow(peer, svc, svcStatus, self))
		}
	}

	if added == 0 {
		body.Add(wrappingLabel("No other members on this network yet."))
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

	text := strings.Join(ports, ", ") + " - " + svc.Name

	if svc.Description != "" {
		text += " - " + svc.Description
	}

	var icon fyne.CanvasObject = widget.NewIcon(laCogIcon())

	if svc.Icon != "" {
		if img := iconImage(svc.Icon); img != nil {
			icon = img
		}
	}

	// The address and name wrap so a long entry reflows within the narrow
	// width instead of pinning the row's minimum (an unwrapping label in the
	// border's center would pin the row at the full one-line text width).
	objects := []fyne.CanvasObject{wrappingLabel(text)}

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

	return container.NewBorder(nil, nil, icon,
		a.serviceStatusIcon(peer.ID+"/"+svc.Name, svcStatus),
		container.NewVBox(objects...))
}

// serviceStatusIcon renders a service's reachability: a green check for
// reachable, a red cross for unreachable, and a plain (foreground) dot when
// there is no report yet. The color carries the state (green = good, red =
// bad, neutral = unknown).
func (a *App) serviceStatusIcon(key string, svcStatus map[string]bool) *widget.Icon {
	reachable, ok := svcStatus[key]

	if !ok {
		return widget.NewIcon(laDotIcon())
	}

	if reachable {
		return laColoredIcon("status-reachable", laCheckSVG, theme.ColorNameSuccess)
	}

	return laColoredIcon("status-unreachable", laTimesSVG, theme.ColorNameError)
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
// browser is started); on success the status bar returns to the usual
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

// loopbackURLHost reports whether host is a 127.0.0.0/8 loopback address.
// Browser URLs are built from the peer addresses the server advertises in the
// topology; anything that is not a local loopback IP must never reach the OS
// browser launcher.
func loopbackURLHost(host string) bool {
	ip := net.ParseIP(host)

	if ip == nil {
		return false
	}

	v4 := ip.To4()

	return v4 != nil && v4[0] == 127
}

// peerServiceURL builds the browser URL of an HTTP service as seen from this
// client: the service's browser port on the peer's local loopback IP. Own
// services are an exception - this client binds no listener at its own peer
// IP, so they are reached on 127.0.0.1. ok is false when the peer's address
// is not a loopback IP; the caller then omits the browser button entirely
// (the service row still shows its address text).
func peerServiceURL(peer protocol.Peer, svc protocol.Service, self string) (string, bool) {
	host := peer.LocalIP

	if host == "" || peer.ID == self {
		host = "127.0.0.1"
	}

	if !loopbackURLHost(host) {
		return "", false
	}

	return "http://" + host + ":" + strconv.Itoa(serviceBrowserPort(svc)) + "/", true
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
