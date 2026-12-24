//go:build windows

package notify

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// The AUMID must match the Start Menu shortcut created by ensureShortcut.
const windowsAUMID = "io.umbralink"

func resolveWorkDir(opt string) string {
	if opt != "" {
		return opt
	}

	if cache, err := os.UserCacheDir(); err == nil && cache != "" {
		return filepath.Join(cache, "umbralink", "notify")
	}

	return filepath.Join(os.TempDir(), "umbralink-notify")
}

func (n *Notifier) showPlatform(p *prepared) error {
	if err := ensureShortcut(); err != nil {
		n.warnf("failed to create/update the Windows Start Menu shortcut with AUMID %s (%v); the toast may not appear", windowsAUMID, err)
	}

	silent := false

	if len(p.soundPCM) > 0 {
		if err := audioReady(); err != nil {
			n.warnf("custom notification sound could not be played (%v); falling back to the default Windows toast sound", err)
		} else {
			// The custom sound is played by us after the toast is shown;
			// silence the toast so the default sound does not double up.
			silent = true
		}
	}

	xmlData := buildToastXML(p.title, p.message, p.iconPath, silent, p.clickURL)

	if err := os.MkdirAll(n.workDir, 0o700); err != nil {
		return fmt.Errorf("notify: create work directory: %w", err)
	}

	f, err := os.CreateTemp(n.workDir, "toast-*.xml")

	if err != nil {
		n.warnf("notification failed: %v", err)
		return fmt.Errorf("notify: create toast file: %w", err)
	}

	xmlPath := f.Name()

	defer os.Remove(xmlPath)

	if _, err := f.WriteString(xmlData); err != nil {
		_ = f.Close()
		n.warnf("notification failed: %v", err)
		return fmt.Errorf("notify: write toast XML: %w", err)
	}

	if err := f.Close(); err != nil {
		n.warnf("notification failed: %v", err)
		return fmt.Errorf("notify: close toast XML: %w", err)
	}

	ps, err := powershellPath()

	if err != nil {
		n.warnf("notification attempted but Windows PowerShell is unavailable (%v); notifications are unsupported on this host", err)
		return fmt.Errorf("%w: %v", ErrUnsupported, err)
	}

	cmd := exec.Command(ps,
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-Command", windowsToastScript)

	cmd.Env = append(os.Environ(),
		"UMBRALINK_TOAST_XML="+xmlPath,
		"UMBRALINK_TOAST_APPID="+windowsAUMID,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}

	out, err := cmd.CombinedOutput()

	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}

		n.warnf("notification failed: %s", msg)
		return fmt.Errorf("notify: Windows toast failed: %w: %s", err, msg)
	}

	if silent {
		if err := playPCM(p.soundPCM); err != nil {
			n.warnf("custom notification sound could not be played (%v)", err)
		}
	}

	return nil
}

func powershellPath() (string, error) {
	if root := os.Getenv("SystemRoot"); root != "" {
		p := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")

		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}

	return exec.LookPath("powershell.exe")
}

// windowsToastScript reads the XML and AUMID from environment variables, so
// user-supplied text is never interpolated into a PowerShell script.
const windowsToastScript = `$ErrorActionPreference = 'Stop'
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] > $null
$xmlText = Get-Content -Raw -Encoding UTF8 -LiteralPath $env:UMBRALINK_TOAST_XML
$xml = New-Object Windows.Data.Xml.Dom.XmlDocument
$xml.LoadXml($xmlText)
$toast = [Windows.UI.Notifications.ToastNotification]::new($xml)
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier($env:UMBRALINK_TOAST_APPID).Show($toast)`

func buildToastXML(title, message, iconPath string, silent bool, clickURL string) string {
	var b strings.Builder

	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><toast><visual><binding template="ToastGeneric">`)

	b.WriteString(`<text>`)
	writeXMLEscaped(&b, title)
	b.WriteString(`</text><text>`)
	writeXMLEscaped(&b, message)
	b.WriteString(`</text>`)

	if iconPath != "" {
		b.WriteString(`<image placement="appLogoOverride" src="`)
		writeXMLEscaped(&b, fileURI(iconPath))
		b.WriteString(`"/>`)
	}

	b.WriteString(`</binding></visual>`)

	if clickURL != "" {
		// Protocol activation opens the URL with the OS default handler when
		// the toast body is clicked.
		b.WriteString(`<actions><action content="" activationType="protocol" arguments="`)
		// Escape as an XML attribute (quotes, ampersands, <, >).
		var buf bytes.Buffer

		_ = xml.EscapeText(&buf, []byte(clickURL))
		b.WriteString(strings.ReplaceAll(buf.String(), `"`, "&#34;"))
		b.WriteString(`"/></actions>`)
	}

	if silent {
		b.WriteString(`<audio silent="true"/>`)
	}

	b.WriteString(`</toast>`)

	return b.String()
}

func writeXMLEscaped(b *strings.Builder, s string) {
	var buf bytes.Buffer

	_ = xml.EscapeText(&buf, []byte(s))

	b.Write(buf.Bytes())
}

func fileURI(path string) string {
	slash := filepath.ToSlash(path)

	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}

	u := url.URL{Scheme: "file", Path: slash}

	return u.String()
}
