//go:build !nogui

package ui

import (
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/protocol"
)

// trustLine is the one-line summary shown under a client peer's name: its
// verification state plus the fingerprint the user should compare out of
// band.
func trustLine(info client.PeerInfo) string {
	fp := info.Fingerprint

	if fp == "" {
		return "Identity key not announced - end-to-end encryption unavailable"
	}

	switch info.State {
	case client.TrustVerified:
		return "Verified - " + fp
	case client.TrustChanged:
		return "KEY CHANGED - " + fp + " (compare with the peer, then re-verify)"
	default:
		return "Unverified - " + fp
	}
}

// trustLabel renders the trust line with a state color: a verified peer gets
// plain neutral text and no icon (the old state dot was confused with the
// peer's online/offline dot); an unverified peer gets orange warning text with
// a warning triangle; a changed key gets the same treatment in the error
// color. The text is a RichText segment with a themed ColorName, so the color
// is re-resolved automatically when the theme mode is toggled (no tab rebuild
// needed).
func trustLabel(info client.PeerInfo) fyne.CanvasObject {
	var (
		icon   fyne.CanvasObject
		colorN = theme.ColorNameForeground
	)

	switch info.State {
	case client.TrustVerified:
		// Neutral text, no icon.
	case client.TrustChanged:
		colorN = theme.ColorNameError
		icon = laColoredIcon("peer-trust-changed", laExclamationTriangleSVG, theme.ColorNameError)
	default:
		colorN = theme.ColorNameWarning
		icon = laColoredIcon("peer-trust-unverified", laExclamationTriangleSVG, theme.ColorNameWarning)
	}

	style := widget.RichTextStyleInline

	style.ColorName = colorN
	style.Alignment = fyne.TextAlignLeading

	line := widget.NewRichText(&widget.TextSegment{
		Text:  trustLine(info),
		Style: style,
	})

	line.Wrapping = fyne.TextWrapWord

	return container.NewBorder(nil, nil, icon, nil, line)
}

// peerHeader renders one member's header: the online/offline dot and the
// member name, plus (for client peers) the identity-verification line and the
// Verify / Forget action. The server peer is deliberately excluded: its
// services terminate at the server, which is supposed to see them.
func (a *App) peerHeader(peer protocol.Peer) fyne.CanvasObject {
	// The role label uses the topology's IsServer flag for display only. The
	// decision to show a verification line (and whether to encrypt) must NOT
	// trust that flag: it comes from the server. peerTrustInfo returns an
	// entry only for peers the client actually treats as clients (see
	// Client.isServerPeer).
	role := "client"
	dot := laColoredIcon("peer-online", laDotSVG, theme.ColorNameSuccess)

	if peer.IsServer {
		role = "server"
	}

	if !peer.Online {
		role += ", offline"
		dot = laColoredIcon("peer-offline", laDotSVG, theme.ColorNameError)
	}

	name := wrappingLabelWithStyle(fmt.Sprintf("%s (%s)", peer.ID, role),
		fyne.TextAlignLeading, fyne.TextStyle{Bold: true})

	head := container.NewBorder(nil, nil, dot, nil, name)

	info, ok := a.peerTrustInfo(peer.ID)

	if !ok {
		// The authenticated server (or a peer with no identity): no trust
		// line.
		return head
	}

	var action *widget.Button

	switch info.State {
	case client.TrustVerified:
		action = widget.NewButtonWithIcon("Forget", laTrashIcon(), func() {
			a.forgetPeer(info.Name)
		})
	default:
		label := "Verify"

		if info.State == client.TrustChanged {
			label = "Re-verify"
		}

		action = widget.NewButtonWithIcon(label, laIdentityIcon(), func() {
			a.showVerifyPeerDialog(info)
		})
	}

	action.Importance = widget.LowImportance

	line := container.NewBorder(nil, nil, nil, action, trustLabel(info))

	return stackWith(newWrapStack(4), head, line)
}

// peerTrustInfo returns the trust view of one peer from the live client.
func (a *App) peerTrustInfo(name string) (client.PeerInfo, bool) {
	a.mu.Lock()

	cl := a.cl

	a.mu.Unlock()

	if cl == nil {
		return client.PeerInfo{}, false
	}

	return cl.PeerInfoFor(name)
}

// checkPeerTrust shows the one-time introduction and warns about changed keys.
// It must run on the UI thread (it opens dialogs); it is called from the
// OnTopology callback inside fyne.Do.
func (a *App) checkPeerTrust() {
	a.mu.Lock()

	cl := a.cl
	shown := a.trustIntroShown

	a.mu.Unlock()

	if cl == nil {
		return
	}

	infos := cl.PeerInfos()

	if len(infos) > 0 && !shown {
		a.trustIntroShown = true
		a.saveSettings()
		showTrustIntro(a.win)
	}

	for _, info := range infos {
		if info.State != client.TrustChanged {
			continue
		}

		key := info.Server + "\x00" + info.Name + "\x00" + info.Fingerprint

		a.mu.Lock()

		if a.warnedChanged[key] {
			a.mu.Unlock()

			continue
		}

		a.warnedChanged[key] = true

		a.mu.Unlock()

		peer := info

		a.showChangedKeyWarning(peer)
	}
}

// showVerifyPeerDialog asks the user to compare the peer's fingerprint out of
// band and confirm it. Marking verified pins exactly the advertised key.
func (a *App) showVerifyPeerDialog(info client.PeerInfo) {
	if info.Fingerprint == "" {
		dialog.ShowInformation("Cannot verify", "This peer has not announced an identity key yet.", a.win)

		return
	}

	changed := info.State == client.TrustChanged

	body := wrappingLabel(
		"Compare this fingerprint with the one shown in " + info.Name +
			"'s client (Identity tab), e.g. in person or over a call.\n\n" +
			"If it matches, mark the peer verified. Their identity key is then pinned " +
			"on this device: a later key substitution is detected, and in strict mode refused.")

	if changed {
		body = wrappingLabel(
			"Warning: " + info.Name + " previously presented a different identity key.\n\n" +
				"This can happen after a legitimate re-install, or it can mean someone is " +
				"impersonating the peer. Confirm the fingerprint with the peer out of band " +
				"before verifying the new key.")
	}

	fp := widget.NewLabelWithStyle(formatFingerprint(info.Fingerprint),
		fyne.TextAlignCenter, fyne.TextStyle{Bold: true})

	fp.Selectable = true
	fp.Wrapping = fyne.TextWrapWord

	// Put the peer and server on their own wrapping lines: a single
	// non-wrapping "Peer: ... Server: ..." label pins the whole modal wider
	// than a phone screen and makes the paragraphs overflow sideways.
	peer := wrappingLabel("Peer: " + info.Name)
	server := wrappingLabel("Server: " + info.Server)

	vbox := stackWith(newWrapStack(8), body, widget.NewSeparator(), fp, peer, server)
	scroll := container.NewVScroll(vbox)

	title := "Verify peer identity"

	if changed {
		title = "Verify new identity key"
	}

	// Pin exactly the key whose fingerprint is displayed. Re-reading the
	// live key at confirm time would let a malicious server swap it between
	// display and confirmation (a TOCTOU that defeats the out-of-band check).
	d := dialog.NewCustomConfirm(title, "Mark verified", "Cancel", shadowlessScroll(scroll), func(confirmed bool) {
		if !confirmed {
			return
		}

		a.verifyPeerKey(info.Name, info.Key)
	}, a.win)

	fitScrollDialogToCanvas(a.win, d, scroll, vbox)
	d.Show()
}

// verifyPeerKey pins the exact key the user compared (see showVerifyPeerDialog)
// and refreshes the member list.
func (a *App) verifyPeerKey(name, key string) {
	a.mu.Lock()

	cl := a.cl

	a.mu.Unlock()

	if cl == nil {
		return
	}

	if err := cl.VerifyPeerKey(name, key); err != nil {
		dialog.ShowError(err, a.win)

		return
	}

	a.mu.Lock()

	for k := range a.warnedChanged {
		if strings.HasSuffix(k, "\x00"+name+"\x00"+key) || strings.Contains(k, "\x00"+name+"\x00") {
			delete(a.warnedChanged, k)
		}
	}

	a.mu.Unlock()

	a.setBars("Marked " + name + " as verified")

	a.rebuildServicesTab()
}

// forgetPeer removes a peer's verification decision.
func (a *App) forgetPeer(name string) {
	a.mu.Lock()

	cl := a.cl

	a.mu.Unlock()

	if cl == nil {
		return
	}

	if err := cl.ForgetPeer(name); err != nil {
		dialog.ShowError(err, a.win)

		return
	}

	a.setBars("Removed the verification for " + name)
	a.rebuildServicesTab()
}

// showChangedKeyWarning warns that a verified peer now advertises a different
// identity key.
func (a *App) showChangedKeyWarning(info client.PeerInfo) {
	body := wrappingLabel(
		"The identity key of " + info.Name + " no longer matches the key you verified.\n\n" +
			"Until you verify the new key, tunnels to this peer cannot be trusted: an " +
			"active attacker (for example a compromised server) may be impersonating it. " +
			"Tunnels to this peer are refused while \"Require verified peers\" is enabled.")

	fp := widget.NewLabelWithStyle(formatFingerprint(info.Fingerprint),
		fyne.TextAlignCenter, fyne.TextStyle{Bold: true})

	fp.Wrapping = fyne.TextWrapWord
	fp.Selectable = true

	vbox := stackWith(newWrapStack(8), body, widget.NewSeparator(), fp)
	scroll := container.NewVScroll(vbox)

	d := dialog.NewCustomConfirm("Peer identity changed", "Re-verify", "Later",
		shadowlessScroll(scroll), func(confirmed bool) {
			if confirmed {
				a.showVerifyPeerDialog(info)
			}
		}, a.win)

	fitScrollDialogToCanvas(a.win, d, scroll, vbox)
	d.Show()
}

// showTrustIntro explains the trust model once, on the first connection that
// includes other clients.
func showTrustIntro(win fyne.Window) {
	body := wrappingLabel(
		"Tunnels between clients are end-to-end encrypted: this server relays the " +
			"traffic but cannot read it.\n\n" +
			"By default each peer's identity key comes from the server. That protects " +
			"you from a passive server, but not from an actively malicious one.\n\n" +
			"To rule that out, compare a peer's fingerprint with them out of band and mark " +
			"their identity as verified in the Services tab. Verified keys are pinned: a " +
			"later change is flagged. Turn on \"Require verified peers\" in Settings to " +
			"refuse unverified peers entirely.\n\n" +
			"Services hosted by the server itself stay visible to the server operator.")

	stack := stackWith(newWrapStack(0), body)
	scroll := container.NewVScroll(stack)

	d := dialog.NewCustom("End-to-end encryption", "Got it", shadowlessScroll(scroll), win)

	fitScrollDialogToCanvas(win, d, scroll, stack)
	d.Show()
}

// formatFingerprint groups a base64 fingerprint into 4-character blocks so it
// can be compared reliably out of band.
func formatFingerprint(fp string) string {
	var b strings.Builder

	for i, r := range fp {
		if i > 0 && i%4 == 0 {
			b.WriteByte(' ')
		}

		b.WriteRune(r)
	}

	return b.String()
}
