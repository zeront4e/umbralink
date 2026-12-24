//go:build !nogui

package ui

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/httpapi"
)

func (a *App) buildHTTPAPISection() {
	a.settingsBody.Add(widget.NewSeparator())

	a.settingsBody.Add(sectionLabel("HTTP API"))

	a.settingsBody.Add(wrappingLabel("Expose typed actions to software on this host. Off by default. Every action requires an access token sent as a Bearer token; tokens are created here and never shown again."))

	if a.httpAPI == nil {
		msg := "HTTP API state is unavailable."

		if a.httpAPIErr != nil {
			msg = "HTTP API disabled: " + a.httpAPIErr.Error()
		}

		a.settingsBody.Add(wrappingLabel(msg))

		return
	}

	mgr := a.httpAPI

	st := mgr.Status()

	settings := st.Settings

	enable := widget.NewCheck("Enable HTTP API", nil)

	enable.SetChecked(settings.Enabled)

	addrEntry := widget.NewEntry()

	addrEntry.SetText(settings.ListenAddress)

	addrEntry.SetPlaceHolder("127.0.0.1")

	portEntry := widget.NewEntry()

	portEntry.SetText(strconv.Itoa(settings.Port))

	portEntry.SetPlaceHolder("8008")

	statusLabel := wrappingLabel(apiRuntimeSummary(st))

	if st.ListenError != "" || st.AccessLogError != "" {
		statusLabel.Importance = widget.DangerImportance
	}

	formStatus := wrappingLabel("")

	apply := func() {
		port, err := strconv.Atoi(strings.TrimSpace(portEntry.Text))

		if err != nil {
			formStatus.SetText("Port must be a number between 1 and 65535.")

			formStatus.Importance = widget.DangerImportance

			formStatus.Refresh()

			return
		}

		next := httpapi.Settings{
			Enabled:       enable.Checked,
			ListenAddress: strings.TrimSpace(addrEntry.Text),
			Port:          port,
		}

		if err := httpapi.ValidateSettings(next); err != nil {
			formStatus.SetText("Not applied: " + err.Error())

			formStatus.Importance = widget.DangerImportance

			formStatus.Refresh()

			return
		}

		if err := mgr.Apply(next); err != nil {
			formStatus.SetText("Not applied: " + err.Error())

			formStatus.Importance = widget.DangerImportance

			formStatus.Refresh()

			return
		}

		a.refreshSettingsTab()
	}

	applyBtn := widget.NewButton("Apply HTTP API settings", func() {
		port, _ := strconv.Atoi(strings.TrimSpace(portEntry.Text))

		next := httpapi.Settings{Enabled: enable.Checked, ListenAddress: strings.TrimSpace(addrEntry.Text), Port: port}

		if next.Enabled && net.ParseIP(next.ListenAddress) != nil && !httpapi.IsLoopbackAddress(next.ListenAddress) {
			dialog.NewConfirm("Expose the HTTP API beyond loopback?",
				"The API uses plain HTTP. Binding it to "+next.ListenAddress+
					" sends access tokens and responses unencrypted over the network.\n\nContinue?",
				func(ok bool) {
					if ok {
						apply()
					}
				}, a.win).Show()

			return
		}

		apply()
	})

	a.settingsBody.Add(enable)

	a.settingsBody.Add(container.NewVBox(
		wrappingLabel("Listen interface (IP address):"),
		addrEntry,
		wrappingLabel("Port (1-65535):"),
		portEntry,
	))

	a.settingsBody.Add(applyBtn)

	a.settingsBody.Add(formStatus)

	a.settingsBody.Add(statusLabel)

	if st.Running {
		docs := st.URL + "/api/docs"

		a.settingsBody.Add(container.NewHBox(wrappingLabel("Swagger UI: "), func() fyne.CanvasObject {
			l := wrappingLabel(docs)

			l.Selectable = true

			return l
		}()))
	}

	if !st.Settings.Enabled && st.ListenError != "" {
		a.settingsBody.Add(wrappingLabel("The API remains off; the last bind error is shown above."))
	}

	a.settingsBody.Add(wrappingLabel("These settings belong only to this client process. The server has its own HTTP API, configured in the server web UI. If both run on this host, give them different ports."))

	// --- access tokens ----------------------------------------------------
	a.settingsBody.Add(widget.NewSeparator())

	a.settingsBody.Add(widget.NewLabelWithStyle("Access tokens", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}))

	a.settingsBody.Add(wrappingLabel("Each token authorizes every action on this client's API. Revocation takes effect immediately. Labels are only for identifying tokens and are not secret."))

	tokens := mgr.Tokens()

	if len(tokens) == 0 {
		a.settingsBody.Add(wrappingLabel("No access tokens yet. Create one before enabling the API; without tokens every request is rejected."))
	}

	for _, tok := range tokens {
		tok := tok

		summary := fmt.Sprintf("%s\nID %s · created %s", tok.Label, tok.ID, tok.CreatedAt.Local().Format("2006-01-02 15:04"))

		if tok.LastUsed != nil {
			summary += " · last used " + tok.LastUsed.Local().Format("2006-01-02 15:04:05")
		} else {
			summary += " · never used"
		}

		rowLabel := wrappingLabel(summary)

		logBtn := widget.NewButton("Access log", func() {
			a.showHTTPAPILogs(tok.ID, tok.Label)
		})

		revokeBtn := widget.NewButton("Revoke", func() {
			a.confirmHTTPAPIRevoke(tok)
		})

		revokeBtn.Importance = widget.DangerImportance

		buttons := container.NewHBox(logBtn, revokeBtn)

		if a.compact {
			buttons = container.NewVBox(logBtn, revokeBtn)
		}

		a.settingsBody.Add(container.NewVBox(rowLabel, buttons))

		a.settingsBody.Add(widget.NewSeparator())
	}

	createBtn := widget.NewButton("Create access token…", func() {
		a.showHTTPAPICreateToken()
	})

	a.settingsBody.Add(createBtn)

	allLogs := widget.NewButton("View all API requests", func() {
		a.showHTTPAPILogs("", "All requests")
	})

	a.settingsBody.Add(allLogs)
}

func apiRuntimeSummary(st httpapi.RuntimeStatus) string {
	if !st.Settings.Enabled {
		return "Status: disabled."
	}

	if st.Running {
		msg := "Status: listening on " + st.URL + "."

		if st.ListenError != "" {
			msg += " The desired address could not be bound (" + st.ListenError + "), so the previous listener is still serving."
		}

		if st.AccessLogError != "" {
			msg += " Access log file error: " + st.AccessLogError + "."
		}

		return msg
	}

	if st.ListenError != "" {
		return "Status: enabled but not listening: " + st.ListenError + "."
	}

	return "Status: enabled but not listening."
}

func (a *App) showHTTPAPICreateToken() {
	mgr := a.httpAPI

	if mgr == nil {
		return
	}

	label := widget.NewEntry()

	label.SetPlaceHolder("e.g. home automation")

	body := container.NewVBox(
		wrappingLabel("Choose a label so you can recognize this token later. The token itself is shown only once after creation."),
		label,
	)

	d := dialog.NewCustomConfirm("Create access token", "Create", "Cancel", body, func(ok bool) {
		if !ok {
			return
		}

		created, err := mgr.AddToken(label.Text)

		if err != nil {
			showErrorModal(a.win, "Create access token", err.Error(), nil)

			return
		}

		a.showCreatedHTTPAPIToken(created)

		a.refreshSettingsTab()
	}, a.win)

	d.Show()

	d.Resize(fyne.NewSize(dialogWidth(a.win), d.MinSize().Height))
}

func (a *App) showCreatedHTTPAPIToken(created httpapi.CreatedToken) {
	mgr := a.httpAPI

	tokenEntry := widget.NewEntry()

	tokenEntry.SetText(created.Token)

	base := ""

	if mgr != nil {
		base = mgr.Status().URL
	}

	hint := "Copy this token now. It is stored only as a hash and cannot be shown again. If you lose it, revoke it and create a new one."

	if base != "" {
		hint += "\n\nAPI: " + base + "\nSwagger UI: " + base + "/api/docs"
	}

	body := container.NewVBox(
		wrappingLabel("Token \""+created.Label+"\" was created."),
		tokenEntry,
		wrappingLabel(hint),
	)

	d := dialog.NewCustomConfirm("Access token created", "Copy", "Close", body, func(copyToken bool) {
		if copyToken && a.fyneApp != nil && a.fyneApp.Clipboard() != nil {
			a.fyneApp.Clipboard().SetContent(created.Token)
		}

		tokenEntry.SetText("")
	}, a.win)

	d.Show()

	d.Resize(fyne.NewSize(dialogWidth(a.win), d.MinSize().Height))
}

func (a *App) confirmHTTPAPIRevoke(tok httpapi.TokenInfo) {
	mgr := a.httpAPI

	if mgr == nil {
		return
	}

	dialog.NewConfirm("Revoke access token",
		fmt.Sprintf("Revoke \"%s\" (ID %s)?\n\nRequests using this token will fail immediately. This cannot be undone; create a new token instead.", tok.Label, tok.ID),
		func(ok bool) {
			if !ok {
				return
			}

			if err := mgr.RevokeToken(tok.ID); err != nil {
				showErrorModal(a.win, "Revoke access token", err.Error(), nil)

				return
			}

			a.refreshSettingsTab()
		}, a.win).Show()
}

func (a *App) showHTTPAPILogs(tokenID, title string) {
	mgr := a.httpAPI

	if mgr == nil {
		return
	}

	body := container.NewVBox()

	build := func() {
		entries := mgr.Logs(tokenID, 200)

		body.Objects = nil

		if len(entries) == 0 {
			body.Add(wrappingLabel("No API requests have been recorded for this view yet."))

			body.Refresh()

			return
		}

		for _, e := range entries {
			line := fmt.Sprintf("%s · %d · %d ms\n%s",
				e.Time.Local().Format("2006-01-02 15:04:05"),
				e.Status,
				e.DurationMS,
				e.Endpoint,
			)

			if e.Remote != "" {
				line += " · from " + e.Remote
			}

			if tokenID == "" {
				if e.TokenID != "" {
					line += " · token " + e.TokenID
				} else {
					line += " · unauthenticated"
				}
			}

			body.Add(wrappingLabel(line))

			body.Add(widget.NewSeparator())
		}

		body.Refresh()
	}

	build()

	refresh := widget.NewButton("Refresh", build)

	scroll := container.NewVScroll(body)

	content := container.NewBorder(refresh, nil, nil, nil, scroll)

	d := dialog.NewCustom(title+" · access log", "Close", content, a.win)

	d.Show()

	fitDialogToCanvas(a.win, d, scroll, 480)
}
