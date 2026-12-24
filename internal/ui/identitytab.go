//go:build !nogui

package ui

import (
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/platform"
	"github.com/zeront4e/umbralink/internal/security"
)

// buildIdentityTab builds the identity tab (populated by refreshIdentityTab).
// The header is fixed on top and the body scrolls: the scroll caps the tab's
// minimum height while the wrapping labels keep its minimum width small, so
// the window can be shrunk far below the full content size (AppTabs reports
// the maximum min size of all tab contents).
func (a *App) buildIdentityTab() {
	a.identityBody = newWrapStack(8)

	body, scroll := marginsScroll(a.identityBody)
	a.identityScroll = scroll

	a.identityTab = container.NewBorder(
		container.NewPadded(container.NewVBox(
			widget.NewLabelWithStyle("Client identity", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
			wrappingLabel("Each client authenticates to the server with a hybrid post-quantum keypair (Ed25519 + ML-DSA-65). The private key is stored encrypted under your passphrase (or the device credential store)."),
			widget.NewSeparator(),
		)),
		nil, nil, nil,
		container.NewPadded(body),
	)

	a.refreshIdentityTab()
}

func (a *App) refreshIdentityTab() {
	if a.identityScroll != nil {
		off := a.identityScroll.Offset
		defer func() {
			a.identityBody.Refresh()
			a.identityScroll.Refresh()
			a.identityScroll.ScrollToOffset(off)
		}()
	}

	a.identityBody.Objects = nil

	if !a.ident.Exists() {
		stackAdd(a.identityBody, widget.NewLabel("No identity exists yet."))

		newBtn := widget.NewButtonWithIcon("Create keypair", laPlusIcon(), func() {
			a.promptIdentity(func(id *client.Identity, err error) {
				if err != nil {
					a.setBars("Identity error: " + err.Error())
					return
				}
				fyne.Do(a.refreshIdentityTab)
			})
		})

		stackAdd(a.identityBody, wrappingLabel("A keypair is created the first time you connect, or you can create one now."))
		stackAdd(a.identityBody, newBtn)

		return
	}

	meta, err := a.ident.Meta()

	if err != nil {
		// Wrapping: the error is one long token (a file path or crypto
		// detail) and must not pin the tab wider than a narrow (phone)
		// screen.
		stackAdd(a.identityBody, wrappingLabel("Stored identity could not be read: "+err.Error()))

		// Recovery: an unreadable identity (for example a pre-2.0 legacy
		// key the post-quantum store rejects) can never be unlocked, so
		// offer a replacement instead of dead-ending on the error.
		stackAdd(a.identityBody, wrappingLabel("You can create a new keypair to replace it."))
		stackAdd(a.identityBody, widget.NewButtonWithIcon("Create new keypair", laPlusIcon(), func() {
			a.showCreateKeypairDialog(func(err error) {
				if err != nil {
					a.setBars("Identity error: " + err.Error())
					return
				}
				fyne.Do(a.refreshIdentityTab)
			})
		}))

		return
	}

	// The name wraps so a long client name reflows within the narrow width
	// instead of pinning the row's minimum width.
	name := wrappingLabelWithStyle("Name: "+meta.Name, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	// Wrapping (not plain) labels: their min width is only the longest word,
	// so these rows cannot pin the tab wider than a narrow (phone) screen -
	// AppTabs reports the max min size of all tabs, and a single plain label
	// plus a full-text button in one row overflowed the phone and made the
	// whole canvas pan sideways.
	created := wrappingLabel("Created: " + meta.CreatedAt.Format("2006-01-02 15:04:05"))
	fpr := security.PublicKeyFingerprint(meta.PubKey)

	keyID := security.ShortKeyID(fpr)
	keyIDLabel := wrappingLabelWithStyle("Key ID: "+keyID, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})

	copyKeyIDBtn := widget.NewButtonWithIcon("Copy key ID", laCopyIcon(), func() {
		a.fyneApp.Clipboard().SetContent(keyID)
	})

	fprLabel := wrappingLabel("Key fingerprint: " + fpr)

	pubKeyToken := security.EncodePublicKey(meta.PubKey)
	pubField, _ := a.newValueField(pubKeyToken, false, nil)

	copyBtn := widget.NewButtonWithIcon("Copy public key", laCopyIcon(), func() {
		a.fyneApp.Clipboard().SetContent(pubKeyToken)
	})

	safeName := meta.Name

	if !nameRe.MatchString(safeName) {
		safeName = "<invalid-client-name>"
	}

	register := wrappingLabel("Register this key on the server with:")
	registerCommand := fmt.Sprintf("umbralink server client add -name %s -ip 127.0.42.2 -key %s", safeName, pubKeyToken)
	registerField, _ := a.newValueField(registerCommand, false, nil)

	copyRegBtn := widget.NewButtonWithIcon("Copy command", laCopyIcon(), func() {
		a.fyneApp.Clipboard().SetContent(registerCommand)
	})

	newBtn := widget.NewButtonWithIcon("Create new keypair", laPlusIcon(), func() {
		dialog.NewConfirm("New keypair",
			"Creating a new keypair invalidates the current one on the server. Continue?",
			func(ok bool) {
				if !ok {
					return
				}
				a.showCreateKeypairDialog(func(err error) {
					if err != nil {
						a.setBars("Identity error: " + err.Error())
						return
					}
					fyne.Do(a.refreshIdentityTab)
				})
			}, a.win).Show()
	})

	stackAdd(a.identityBody, name)
	stackAdd(a.identityBody, wrappingLabel("Key algorithm: Ed25519 + ML-DSA-65 (hybrid post-quantum)"))
	stackAdd(a.identityBody, created)
	// Border (label as the expanding center, button right) instead of HBox
	// so the row spans the full card width. The label must not go in the
	// left slot: Fyne's border layout sizes a side slot at its MinSize, so
	// a wrapping label there collapses to a 16px column.
	stackAdd(a.identityBody, container.NewBorder(nil, nil, nil, copyKeyIDBtn, keyIDLabel))
	stackAdd(a.identityBody, fprLabel)
	stackAdd(a.identityBody, widget.NewSeparator())
	stackAdd(a.identityBody, register)
	// Same Border layout as the public-key row below: the entry expands,
	// the copy button sits in the right slot, so the pair spans full width.
	stackAdd(a.identityBody, container.NewBorder(nil, nil, nil, copyRegBtn, registerField))
	stackAdd(a.identityBody, wrappingLabel("or connect to the server's join endpoint and give the admin your key ID to approve you."))
	// The entry is the Border center object (which expands) and the copy
	// button sits in the right slot, so the pair spans the full width.
	stackAdd(a.identityBody, container.NewBorder(nil, nil, nil, copyBtn, pubField))
	stackAdd(a.identityBody, widget.NewSeparator())
	stackAdd(a.identityBody, newBtn)
}

// showCreateKeypairDialog asks for a name and passphrase, generates a fresh
// keypair, stores it (and remembers the passphrase natively, best effort).
// Create stays disabled until both fields are valid. UI thread; cb runs
// asynchronously with the error (nil on success).
func (a *App) showCreateKeypairDialog(cb func(err error)) {
	nameEntry := widget.NewEntry()
	// Prefill from the stored identity only when it is a usable name: a
	// corrupt (e.g. legacy) identity reports "(unknown)", which would land
	// in the field and fail validation.
	if n := a.identityName(); nameRe.MatchString(n) {
		nameEntry.SetText(n)
	}
	nameEntry.SetPlaceHolder("client-a")
	nameEntry.Validator = nameValidator("client name")

	passEntry := widget.NewPasswordEntry()
	passEntry.SetPlaceHolder("password")
	passEntry.Validator = requiredValidator("password")

	showFormDialog(a.win, "New keypair", "Create", "Cancel",
		[]*widget.FormItem{
			{Text: "Client name", Widget: nameEntry, Required: true,
				// Kept short: a form hint is one non-wrapping canvas.Text, so
				// it must fit the narrow (phone) dialog width.
				HintText: "lowercase, digits, or dashes"},
			{Text: "Password", Widget: passEntry, Required: true,
				HintText: "protects the private key (stored encrypted)"},
		},
		func(confirmed bool) {
			if !confirmed {
				cb(nil)
				return
			}

			if nameEntry.Text == "" || passEntry.Text == "" {
				// Defensive: the validators keep Create disabled while a
				// field is empty, so this only runs on a race.
				nameEntry.Validate()
				passEntry.Validate()
				return
			}

			id, err := a.ident.Generate(strings.TrimSpace(nameEntry.Text), passEntry.Text)

			if err != nil {
				cb(err)
				return
			}

			_ = platform.SecretSet(platform.SecretKeyIdentity, passEntry.Text)

			// Replace the cached identity and drop any live session still
			// authenticating with the old key.
			a.stopSession()

			a.mu.Lock()
			a.identity = id
			a.mu.Unlock()

			cb(nil)
		})
}
