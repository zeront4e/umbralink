//go:build !nogui

package ui

import (
	"errors"
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/platform"
)

// promptIdentity walks the user through obtaining an unlocked identity. It
// must be called on the UI thread (it may open dialogs) and reports the
// result asynchronously through done. A nil identity with a nil error means
// the user cancelled.
func (a *App) promptIdentity(done func(id *client.Identity, err error)) {
	// Reuse the identity that was already unlocked in this process (it is
	// cached for automatic reconnection): after the first unlock, connecting —
	// manually or automatically, before or after an idle stop — needs no
	// passphrase prompt. The keypair is memory-only and still disappears with
	// the process.
	a.mu.Lock()
	cached := a.identity
	a.mu.Unlock()

	if cached != nil {
		done(cached, nil)

		return
	}

	// An identity file that exists but cannot be read (a pre-2.0 legacy
	// key, a truncated write) can never unlock, so offer to replace it
	// instead of looping on a passphrase that can never be right.
	var unreadable error

	if a.ident.Exists() {
		if _, err := a.ident.Meta(); err != nil {
			unreadable = err
		}
	}

	if !a.ident.Exists() || unreadable != nil {
		title, body := "No identity",
			"No client identity exists yet.\nCreate a new keypair now?"

		if unreadable != nil {
			title = "Unreadable identity"
			body = "The stored identity could not be read:\n" + unreadable.Error() +
				"\n\nCreate a new keypair to replace it?"
		}

		dialog.NewConfirm(title, body,
			func(ok bool) {
				if !ok {
					done(nil, nil)
					return
				}

				a.showIdentityCreateDialog(func(name, pw string, ok bool) {
					if !ok {
						done(nil, nil)
						return
					}

					if pw == "" {
						done(nil, errors.New("a password is required to protect the key"))
						return
					}

					id, err := a.ident.Generate(name, pw)

					if err != nil {
						done(nil, err)
						return
					}

					// Remember the passphrase in the native credential store
					// (best effort) so future unlocks can use the device prompt.
					_ = platform.SecretSet(platform.SecretKeyIdentity, pw)

					fyne.Do(a.refreshIdentityTab)

					done(id, nil)
				})
			}, a.win).Show()
		return
	}

	// Existing identity: try a non-interactive unlock first (a passphrase
	// given via -password / UMBRALINK_PASSWORD) so scripted runs don't block
	// on the dialog. A mismatch falls through to the interactive prompts.
	a.mu.Lock()

	pw := a.opts.Password

	a.mu.Unlock()

	if pw != "" {
		if id, err := a.ident.Unlock(pw); err == nil {
			// The passphrase is a one-time unlock credential from the
			// command line: once it has opened the identity, clear it so no
			// later code path (or a process-memory dump) sees it. The
			// store re-unlocks from the passphrase dialog on the next
			// connect.
			a.mu.Lock()
			a.opts.Password = ""
			a.mu.Unlock()

			done(id, nil)
			return
		}
	}

	// Try the native (biometric/credential) unlock first.
	if platform.NativeAuthAvailable() {
		if err := platform.PromptNativeAuth("Unlock umbralink identity"); err == nil {
			if pw, ok, err := platform.SecretGet(platform.SecretKeyIdentity); err == nil && ok && pw != "" {
				if id, err := a.ident.Unlock(pw); err == nil {
					done(id, nil)
					return
				}
				// Stored passphrase no longer matches; fall through.
			}
		}
	}

	a.showPassphraseDialog(fmt.Sprintf("Unlock identity %q", a.identityName()), func(pw string, ok bool) {
		if !ok {
			done(nil, nil)
			return
		}

		id, err := a.ident.Unlock(pw)

		if err != nil {
			done(nil, errors.New("wrong password"))
			return
		}

		if platform.NativeAuthAvailable() {
			_ = platform.SecretSet(platform.SecretKeyIdentity, pw)
		}

		done(id, nil)
	})
}

// showIdentityCreateDialog asks for a client name and a password (UI thread).
// Create stays disabled until both are filled in; the name must be a valid
// peer name because the server registers it as-is.
func (a *App) showIdentityCreateDialog(cb func(name, password string, ok bool)) {
	nameEntry := widget.NewEntry()
	nameEntry.SetPlaceHolder("client-a")
	nameEntry.Validator = nameValidator("client name")
	passEntry := widget.NewPasswordEntry()
	passEntry.SetPlaceHolder("password")
	passEntry.Validator = requiredValidator("password")

	showFormDialog(a.win, "New identity", "Create", "Cancel",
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
				cb("", "", false)
				return
			}
			if nameEntry.Text == "" || passEntry.Text == "" {
				// Defensive: the validators keep Create disabled while a
				// field is empty, so this only runs on a race.
				nameEntry.Validate()
				passEntry.Validate()
				return // keep the dialog open
			}
			cb(strings.TrimSpace(nameEntry.Text), passEntry.Text, true)
		})
}

// showPassphraseDialog asks for a password (UI thread). Unlock stays disabled
// until something is typed.
func (a *App) showPassphraseDialog(title string, cb func(password string, ok bool)) {
	passEntry := widget.NewPasswordEntry()
	passEntry.SetPlaceHolder("password")
	passEntry.Validator = requiredValidator("password")

	showFormDialog(a.win, title, "Unlock", "Cancel",
		[]*widget.FormItem{
			{Text: "Password", Widget: passEntry, Required: true,
				HintText: "the passphrase that protects the key"},
		},
		func(confirmed bool) {
			if !confirmed {
				cb("", false)
				return
			}
			if passEntry.Text == "" {
				passEntry.Validate()
				return
			}
			cb(passEntry.Text, true)
		})
}

// identityName returns the stored identity's name for display.
func (a *App) identityName() string {
	meta, err := a.ident.Meta()

	if err != nil {
		return "(unknown)"
	}

	return meta.Name
}
