//go:build !nogui

// Package ui implements the umbralink Fyne GUI client: a list of saved
// servers (with QR import), the "My services" tab (managing this client's
// own exposed services), the "Services" tab (the other members' services,
// one compact section per member), the client identity, the settings, and the
// "Log" tab (a filterable, retention-pruned view of everything the client did
// and is doing, backed by internal/logbook). It builds on the transport-only
// client core in internal/client, so the local 127.0.0.x listeners are managed
// by the core and work identically in headless mode.
package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/httpapi"
	"github.com/zeront4e/umbralink/internal/instance"
	"github.com/zeront4e/umbralink/internal/logbook"
	"github.com/zeront4e/umbralink/internal/platform"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
	"github.com/zeront4e/umbralink/internal/servicenotify"
	"github.com/zeront4e/umbralink/internal/shortcut"
	"github.com/zeront4e/umbralink/internal/version"
)

// dialTimeout bounds the initial WebTransport dial.
const dialTimeout = 20 * time.Second

// fieldRenderSize is the pixel size the DDS gradient field is rasterized at.
// It is rendered well above the typical window size so Fyne's linear downscale
// stays smooth; combined with the per-pixel dither in fieldImage, the
// low-amplitude ramps are band-free. It is fixed (not tied to the window) so
// mode toggles and resizes cost the same and the image need not be re-fitted.
const fieldRenderW, fieldRenderH = 2560, 1600

// narrowWidth is the canvas width (in Fyne logical px) below which the app
// switches to the compact (phone / portrait) layout. A phone in portrait is
// typically ~360-430 logical px wide; the same phone in landscape, and every
// desktop window, is wider, so the regular layout is used there.
const narrowWidth float32 = 640

// tabLabelSpacer is the (invisible) tab-bar label used in the compact
// (phone) layout, so the tabs render icon-only. It is a zero-width space
// rather than the empty string: Fyne's mobile tab button (icon stacked above
// the label) reports a MinSize height of iconSize - innerPadding when the
// label is empty, which is shorter than the icon, so the icon spills past the
// tab bar onto the divider line. A non-empty label makes the button reserve
// the full icon + label height; the zero-width space keeps it invisible.
const tabLabelSpacer = "\u200b"

// Options configures the GUI entry point.
type Options struct {
	// IdentityPath overrides the identity file location (empty = default).
	IdentityPath string
	// Name overrides the client name from the identity file (empty = stored
	// name).
	Name string
	// Password, when set, is used to unlock the identity without an
	// interactive prompt; if it does not match, the GUI falls back to the
	// passphrase dialog.
	Password string
	// Logger overrides the console log destination (empty = stderr). Every
	// line is also recorded in the client log (the Log tab and the on-disk
	// history in the data directory), regardless of this setting.
	Logger *log.Logger

	// Auto-connect settings. When Host is set, a server entry is ensured in
	// the server list and the client connects to it on startup.
	Host       string
	Port       int
	Path       string
	Pin        string
	CAFile     string
	ServerName string
	Insecure   bool
	// RequireVerified, when non-nil, overrides the persisted strict-mode
	// setting (the -require-verified CLI flag).
	RequireVerified *bool

	// Profile is the absolute client data directory chosen by a native
	// shortcut. Empty uses the normal data-directory resolution.
	Profile string
	// ShortcutID is the service shortcut this process was launched to open.
	// A second process forwards it to the running client instead.
	ShortcutID string
}

// App is the running GUI application.
type App struct {
	fyneApp fyne.App
	win     fyne.Window
	logger  *log.Logger
	opts    Options

	// prism is the DDS "Prism" design theme (see theme.go). It may be nil in
	// unit tests that build an App directly.
	prism   *prismTheme
	btnMode *widget.Button
	// field is the full-bleed DDS gradient field painted behind the content
	// (Fyne 2.8 has no canvas background-image API, so it is a stacked
	// canvas.Image; the gradient is low-frequency, so stretching it to the
	// window size is seamless).
	field *canvas.Image

	ident    *client.IdentityStore
	servers  *client.ServerStore
	services *client.ServiceStore
	// settings persists the preferences (settings.json in the data dir);
	// dataDir is the resolved data directory it (and the other stores) live
	// in.
	settings   *client.SettingsStore
	dataDir    string
	httpAPI    *httpapi.Manager
	httpAPIErr error
	// trust persists the manual peer-identity verifications (trust.json in
	// the data dir); requireVerified is the strict-mode preference;
	// trustIntroShown records that the first-run explanation was displayed.
	trust           *client.TrustStore
	requireVerified bool
	trustIntroShown bool
	// warnedChanged tracks peers whose verified key changed, so the warning
	// is shown once per session rather than on every topology update.
	warnedChanged map[string]bool

	// Keep-alive / power preferences (settings.json). The defaults apply when
	// the file predates the settings.
	keepAlive      bool
	idleDisconnect bool
	idleTimeout    time.Duration
	reconnectMax   time.Duration

	// Service notification preferences and the receiver manager (settings.json).
	notifyMgr           *servicenotify.Manager
	notifyMax           int
	notifyWindowMinutes int
	notifyDefaultSound  string
	notifyMuted         map[string]bool
	notifyServiceSounds map[string]string

	mu         sync.Mutex
	connecting bool
	entries    []client.ServerEntry
	mySvcs     []protocol.Service
	selIdx     int
	connected  *client.ServerEntry
	cl         *client.Client
	topo       protocol.Topology
	status     client.Status
	// svcStatus maps "peer/service" to the last known reachability report.
	svcStatus map[string]bool
	// serviceConfigStates maps this client's own service name to the server's
	// reported configuration state (allowed/pending/conflict/not-configured).
	serviceConfigStates       map[string]protocol.ServiceConfigState
	serviceConfigStatusKnown  bool
	serverConfigStatusSupport bool

	// identity caches the unlocked keypair so a lost session can be
	// re-established without asking for the passphrase again. Memory only: a
	// process restart always requires the unlock.
	identity *client.Identity
	// sessionEntry is the server entry the current (or reconnecting) session
	// belongs to.
	sessionEntry *client.ServerEntry
	// activeDial is the client created by the dial currently in flight, so
	// callbacks from an older session cannot be mistaken for the new one
	// while a.cl is still nil.
	activeDial *client.Client
	// keeper supervises the live session (automatic reconnection and the idle
	// power-saving cutoff). sessionGen invalidates callbacks from a keeper
	// whose session was replaced or stopped (a late OnReconnecting/OnStopped
	// must never touch the state of the session that replaced it).
	keeper     *client.Keeper
	sessionGen int
	// Native service shortcuts and their activation queue.
	shortcutStore  *shortcut.Store
	shortcutNative shortcut.Native
	shortcutQueue  chan string
	shortcutInst   *instance.Owner
	lastConnectErr error

	// foreground tracks the Fyne lifecycle state. The idle cutoff only runs
	// while the app is in the background, where the battery savings matter.
	foreground bool
	// elevated is true while the Android wake lock / foreground service (or
	// their no-op stubs) are held for the session, so toggling keep-alive does
	// not re-post the notification on every transition.
	elevated bool
	// done is closed when the window closes, so the Log tab's poll loop stops
	// instead of touching a dead app.
	done chan struct{}
	// reconnecting/reconnectAttempt/reconnectDelay drive the "reconnecting"
	// status text and the server-row state while a session is being
	// re-established.
	reconnecting     bool
	reconnectAttempt int
	reconnectDelay   time.Duration
	// lastStopIdle records that the last session ended because it went idle
	// (so bringing the app back to the foreground may reconnect it);
	// userDisconnected records an explicit stop and suppresses any automatic
	// reconnect until the next explicit connect.
	lastStopIdle     bool
	userDisconnected bool

	// compact is whether the window is currently laid out for a narrow
	// (phone / portrait) screen. It is driven by the canvas resize callback
	// (see onCanvasResized) and re-applied by applyCompact.
	compact bool
	// widgets
	appTabs        *container.AppTabs
	tabItems       []*container.TabItem
	tabNames       []string
	serversList    *widget.List
	serversTab     *fyne.Container
	myServicesTab  *fyne.Container
	servicesTab    *fyne.Container
	identityTab    *fyne.Container
	settingsTab    *fyne.Container
	settingsBody   *fyne.Container
	settingsScroll *container.Scroll
	// The Log tab: the logbook-backed history, its controls and its scroll.
	// logTabIndex is the tab bar position (for visibility checks), logFollow
	// tracks whether the view is pinned to the newest entry, and
	// logVersion/logShown/logTotal let the poll skip an unchanged log and
	// render the "showing N of M" notice.
	logbook           *logbook.Logbook
	logFanout         *logFanout
	logEcho           io.Writer
	sessionStart      time.Time
	logTab            *fyne.Container
	logTabIndex       int
	logControlsHolder *fyne.Container
	logScroll         *container.Scroll
	logBody           *fyne.Container
	orientationGate   *fyne.Container
	orientationGateBG *canvas.Rectangle
	logNotice         *widget.Label
	logNoticeBox      *fyne.Container
	logNoticeShown    bool
	logTitleRow       *fyne.Container
	logCopyBtn        *widget.Button
	logClearBtn       *widget.Button
	logSpanSel        *widget.Select
	logLevelSel       *widget.Select
	logRetentionSel   *widget.Select
	logEnableCheck    *widget.Check
	logSpan           int
	logMinLevel       logbook.Level
	logEnabled        bool
	logRetention      time.Duration
	logFollow         bool
	logVersion        uint64
	logMeasuredWidth  float32
	logShown          int
	logTotal          int
	// brand header elements, re-scaled by applyCompact for narrow screens.
	brandIcon *canvas.Image
	// the server-header buttons (Add server / Import QR); applyCompact drops
	// their text to icon-only in the compact layout.
	serversAddBtn *widget.Button
	serversQRBtn  *widget.Button
	// settingsModeIcon/settingsModeLabel are the (non-interactive) mode
	// indicator of the settings tab, kept in sync by refreshModeIndicators.
	settingsModeIcon  *widget.Icon
	settingsModeLabel *widget.Label
	statusBar         *widget.Label
	servicesBody      *fyne.Container
	servicesScroll    *container.Scroll
	myServicesBody    *fyne.Container
	myServicesScroll  *container.Scroll
	announceBtn       *widget.Button
	identityBody      *fyne.Container
	identityScroll    *container.Scroll
}

// Run builds and runs the GUI. It blocks until the window is closed.
func Run(opts Options) error {
	a := &App{
		opts:         opts,
		logTabIndex:  -1,
		logSpan:      0,
		logMinLevel:  logbook.ParseLevel(client.DefaultLogLevel),
		logEnabled:   client.DefaultLogEnabled,
		logRetention: time.Duration(client.DefaultLogRetentionHours) * time.Hour,
	}
	a.sessionStart = time.Now()

	if opts.Logger != nil {
		a.logger = opts.Logger
	} else {
		a.logger = log.New(os.Stderr, "[umbralink-ui] ", log.LstdFlags)
	}

	var dataDir string

	if opts.Profile != "" {
		// A native shortcut starts umbralink with the profile that created it
		// (data directories are relocatable, so the current pointer is not
		// authoritative for an old shortcut).
		abs, err := filepath.Abs(opts.Profile)
		if err != nil {
			return fmt.Errorf("resolve shortcut profile: %w", err)
		}

		if err := os.MkdirAll(abs, 0o700); err != nil {
			return fmt.Errorf("create shortcut profile: %w", err)
		}

		dataDir = abs
	} else {
		// The data directory (default, or the user-chosen one recorded there)
		// holds the identity, server list, services and preferences.
		baseDir, err := client.BaseDir()

		if err != nil {
			return err
		}

		// Create the default directory before reading the pointer: it is only
		// created 0700 at the first save, so without this a first run would leave
		// it (and the pointer inside it) at the process umask.
		if err := os.MkdirAll(baseDir, 0o700); err != nil {
			return err
		}

		dataDir, err = client.DataDir()

		if err != nil {
			return err
		}

		// The pointer is plain text in a directory that is not private yet, so
		// verify the chain it resolves to is ours before any store is opened.
		dataDir, err = trustedDataDir(a.logger, baseDir, dataDir)

		if err != nil {
			return err
		}
	}

	owner, err := instance.Acquire(dataDir)
	if err != nil {
		return err
	}

	if owner == nil {
		// The GUI is single-instance per profile. A shortcut activation is
		// handed to the running instance; an ordinary second launch exits.
		if opts.ShortcutID != "" {
			if err := instance.Forward(dataDir, opts.ShortcutID); err != nil {
				return err
			}
		}

		return nil
	}

	defer owner.Close()

	a.shortcutInst = owner
	a.dataDir = dataDir

	identityPath := opts.IdentityPath

	if identityPath == "" {
		identityPath = filepath.Join(dataDir, "identity.json")
	}

	ident, err := client.NewIdentityStore(identityPath)

	if err != nil {
		return err
	}

	servers, err := client.NewServerStore(filepath.Join(dataDir, "servers.json"))

	if err != nil {
		return err
	}

	svcs, err := client.NewServiceStore(filepath.Join(dataDir, "myservices.json"))

	if err != nil {
		return err
	}

	settings, err := client.NewSettingsStore(dataDir)

	if err != nil {
		return err
	}

	trustPath := filepath.Join(dataDir, "trust.json")

	if opts.IdentityPath != "" {
		trustPath = filepath.Join(filepath.Dir(opts.IdentityPath), "trust.json")
	}

	trust, err := client.NewTrustStore(trustPath)

	if err != nil {
		return err
	}

	a.ident = ident
	a.servers = servers
	a.services = svcs
	a.settings = settings
	a.trust = trust

	a.shortcutStore = shortcut.NewStore(filepath.Join(dataDir, "shortcuts.json"))
	exe, _ := os.Executable()
	a.shortcutNative = shortcut.NewNative(shortcut.Launch{
		Executable: exe,
		Profile:    dataDir,
		WorkDir:    dataDir,
	})
	a.shortcutQueue = make(chan string, 16)
	if opts.ShortcutID != "" {
		a.shortcutQueue <- opts.ShortcutID
	}
	a.svcStatus = make(map[string]bool)
	a.warnedChanged = make(map[string]bool)

	// A corrupt settings file must fail closed: silently falling back to
	// defaults would clear security-relevant preferences such as
	// RequireVerified.
	prefs, err := settings.Load()

	if err != nil {
		return fmt.Errorf("load settings: %w", err)
	}

	a.requireVerified = prefs.RequireVerified

	if opts.RequireVerified != nil {
		a.requireVerified = *opts.RequireVerified
	}
	a.trustIntroShown = prefs.TrustIntroShown
	a.keepAlive = prefs.KeepAliveEnabled()
	a.idleDisconnect = prefs.IdleDisconnectEnabled()
	a.idleTimeout = prefs.IdleTimeout()
	a.reconnectMax = prefs.ReconnectMaxDelay()
	notifyMax, notifyWindow := prefs.NotificationRateLimit()
	a.notifyMax = notifyMax
	a.notifyWindowMinutes = int(notifyWindow / time.Minute)
	a.notifyMuted = copyBoolMap(prefs.NotificationMutedServices)
	a.notifyServiceSounds = copyStringMap(prefs.NotificationServiceSounds)
	a.notifyDefaultSound = prefs.NotificationDefaultSound

	// The client log: a bounded, retention-pruned history in the data
	// directory, fed by every line the app and the transport core log. The
	// logger is built on a fanout so repointing the logbook (when the data
	// directory moves) also redirects sessions that already hold the logger.
	a.logEnabled = prefs.LoggingEnabled()
	a.logMinLevel = logbook.ParseLevel(prefs.LogMinLevel())
	a.logRetention = prefs.LogRetention()

	a.logEcho = os.Stderr

	if opts.Logger != nil {
		a.logEcho = logLineWriter{lg: opts.Logger}
	}

	a.logbook = logbook.Open(logbook.Options{
		Path:      filepath.Join(dataDir, "umbralink.log"),
		Retention: a.logRetention,
		Level:     a.logMinLevel,
		Enabled:   a.logEnabled,
	})

	a.logFanout = &logFanout{}
	a.logFanout.set(a.logbook.Sink(logbook.LevelAuto, a.logEcho))
	a.logger = log.New(a.logFanout, "", 0)

	a.logger.Printf("--- umbralink %s started (data dir %s) ---", version.Version, dataDir)

	a.rebuildNotificationManager()

	a.initHTTPAPI(dataDir)

	a.entries, err = servers.Load()

	if err != nil {
		return err
	}

	a.mySvcs, err = svcs.Load()

	if err != nil {
		return err
	}

	a.fyneApp = app.New()
	a.fyneApp.SetIcon(appIcon())

	// DDS "Prism" design system: map the tokens onto Fyne's theme API and
	// paint the gradient field as the window backdrop (see theme.go). The
	// mode comes from the persisted preference, falling back to the desktop
	// preference when unset.
	a.prism = newPrismTheme(prefs.Theme)
	a.fyneApp.Settings().SetTheme(a.prism)

	a.win = a.fyneApp.NewWindow("umbralink")

	a.buildUI()

	// Track foreground/background: the idle power-saving cutoff only runs
	// while the app is in the background, and returning to the foreground
	// wakes a waiting reconnect immediately.
	a.mu.Lock()
	a.foreground = true
	a.mu.Unlock()
	if l := a.fyneApp.Lifecycle(); l != nil {
		l.SetOnEnteredForeground(func() {
			a.setAppForeground(true)
			// A returning Android user may just have confirmed a pinned
			// shortcut in the launcher; refresh its action label/state.
			a.refreshShortcutRows()
		})
		l.SetOnExitedForeground(func() { a.setAppForeground(false) })
	}

	a.done = make(chan struct{})

	a.win.SetOnClosed(func() {
		a.closeHTTPAPI()

		a.stopSession()

		if a.done != nil {
			close(a.done)
		}

		a.fyneApp.Quit()
	})

	a.win.Resize(fyne.NewSize(1070, 720))
	a.win.SetMaster()
	a.win.CenterOnScreen()

	// Optional auto-connect (host given on the command line).
	if opts.Host != "" {
		go a.autoConnect()
	}

	// Keep the Log tab live while the app runs (a no-op while it is not the
	// selected tab).
	go a.logRefreshLoop()

	// Native shortcut activations: the first one may have started this
	// process; later ones arrive through the single-instance endpoint.
	go a.forwardShortcutRequests()
	go a.forwardPlatformShortcutRequests()
	go a.shortcutLoop()

	a.win.ShowAndRun()

	a.closeHTTPAPI()

	if a.logbook != nil {
		a.logbook.Close()
	}

	return nil
}

// autoConnect ensures a server entry for opts.Host exists, selects it and
// starts a connection. Explicit CLI flags (opts.Port/Path/Pin/Insecure, which
// are only non-zero when actually passed) override a matching saved entry for
// this run, so a stale entry (e.g. with an old join path) can't hijack the
// auto-connect.
func (a *App) autoConnect() {
	fyne.Do(func() {
		a.mu.Lock()

		idx := -1

		for i, e := range a.entries {
			if e.Host == a.opts.Host && (a.opts.Port == 0 || e.EffectivePort() == a.opts.Port) {
				idx = i
				break
			}
		}

		if idx < 0 {
			e := client.ServerEntry{
				ID:       client.NewServerID(),
				Name:     a.opts.Host,
				Host:     a.opts.Host,
				Port:     a.opts.Port,
				Path:     a.opts.Path,
				Pin:      a.opts.Pin,
				Insecure: a.opts.Insecure,
			}

			a.entries = append(a.entries, e)

			idx = len(a.entries) - 1
		} else {
			e := &a.entries[idx]

			if a.opts.Port != 0 {
				e.Port = a.opts.Port
			}

			if a.opts.Path != "" {
				e.Path = a.opts.Path
			}

			if a.opts.Pin != "" {
				e.Pin = a.opts.Pin
			}

			if a.opts.Insecure {
				e.Insecure = true
			}
		}

		a.selIdx = idx
		a.mu.Unlock()
		a.refreshServersList()
		a.connect()
	})
}

func (a *App) buildUI() {
	// The status bar is a fixed-height footer, so it truncates (with an
	// ellipsis) rather than wrapping: a long error must show as much as fits
	// on one line without growing into multiple lines that cover the tab body,
	// and without clipping ambiguously at the screen edge. A truncating label
	// also reports a small minimum size, so it never pins the window's minimum
	// width. Error text is capped at the source so the visible prefix is
	// meaningful (see platform.execOutputForError).
	statusBar := widget.NewLabel("Not connected")

	statusBar.Truncation = fyne.TextTruncateEllipsis

	a.statusBar = statusBar

	a.buildServersTab()
	a.buildMyServicesTab()
	a.buildServicesTab()
	a.buildIdentityTab()
	a.buildSettingsTab()
	a.buildLogTab()

	// Brand header: the umbralink mark + name + version. The mark is a raw
	// canvas image (not widget.Icon) so it renders at 72px without the
	// theme tint flattening the multi-color icon. applyCompact re-scales it
	// for narrow screens.
	brandIcon := canvas.NewImageFromResource(appIcon())
	brandIcon.SetMinSize(fyne.NewSize(72, 72))
	a.brandIcon = brandIcon
	// Contain keeps the square art un-stretched inside its box.
	brandIcon.FillMode = canvas.ImageFillContain

	// The title uses the custom sizeNameBrandTitle token so it reads larger
	// than the standard heading without rescaling the rest of the app.
	title := widget.NewRichText(&widget.TextSegment{
		Style: widget.RichTextStyle{
			SizeName:  sizeNameBrandTitle,
			TextStyle: fyne.TextStyle{Bold: true},
		},
		Text: "umbralink",
	})

	// The version is the title's sub-line: stacked directly below it and
	// left-aligned with it (a flat HBox would center the smaller label
	// against the 24px title and the baselines would not line up).
	versionLabel := widget.NewLabel("Version: " + version.Version)

	// The mode toggle lives in the top right corner (the theme variant is
	// owned by the Prism theme - Fyne 2.8 exposes no setter). The icon
	// mirrors the current mode (moon = dark, sun = light).
	a.btnMode = widget.NewButtonWithIcon(a.modeLabel(), a.modeIcon(), a.toggleMode)
	a.btnMode.Importance = widget.LowImportance
	a.btnMode.Hide()

	if a.prism != nil {
		a.btnMode.Show()
	}

	// The right slot of a border container stretches to the full height of
	// the row (driven by the 72px brand mark), so the toggle is wrapped in a
	// VBox to keep its natural height, top-aligned in the top-right corner.
	brand := container.NewBorder(nil, nil, sideSpacer(8), container.NewVBox(a.btnMode),
		container.NewHBox(brandIcon, container.NewVBox(title, versionLabel)))

	statusRow := container.NewPadded(a.statusBar)

	// "My services" (this device's own exposed services) sits between
	// Servers and Services (the other members' services); its icon is the
	// device broadcast mark (see myServicesIcon). The Log tab closes the bar:
	// it is where a user sees what actually happened.
	a.tabNames = []string{"Servers", "My services", "Services", "Identity", "Settings", "Log"}

	a.tabItems = []*container.TabItem{
		container.NewTabItemWithIcon(a.tabNames[0], laServerIcon(), a.serversTab),
		container.NewTabItemWithIcon(a.tabNames[1], myServicesIcon(), a.myServicesTab),
		container.NewTabItemWithIcon(a.tabNames[2], laServicesIcon(), a.servicesTab),
		container.NewTabItemWithIcon(a.tabNames[3], laIdentityIcon(), a.identityTab),
		container.NewTabItemWithIcon(a.tabNames[4], laCogIcon(), a.settingsTab),
		container.NewTabItemWithIcon(a.tabNames[5], laListIcon(), a.logTab),
	}

	a.logTabIndex = len(a.tabItems) - 1

	a.appTabs = container.NewAppTabs(a.tabItems...)

	// Render the Log tab fresh whenever the user opens it: the poll only
	// updates the visible tab, so a log built up while another tab was open
	// must be picked up on selection.
	a.appTabs.OnSelected = func(item *container.TabItem) {
		if a.logTabIndex >= 0 && item == a.tabItems[a.logTabIndex] {
			a.refreshLog()
		}
	}

	tabs := a.appTabs

	content := container.NewBorder(
		container.NewPadded(brand),
		statusRow, nil, nil,
		container.NewPadded(tabs))

	// The DDS 5-layer gradient field. Fyne 2.8 has no canvas background-image
	// API, so it is painted as a full-bleed stacked image behind the content
	// (the gradient is low-frequency, so stretching it to the window size is
	// seamless).
	a.field = canvas.NewImageFromImage(fieldImage(a.fieldMode(), fieldRenderW, fieldRenderH))

	a.win.SetPadded(false)

	// The window's root content is wrapped in a resizeReporter so the app can
	// track window resizes (Fyne's Canvas exposes no resize callback) and
	// switch between the regular and the compact (phone) layout. The reporter
	// is the root, so it is resized to the window size.
	reporter := &resizeReporter{
		content:   container.NewStack(a.field, content, a.newOrientationBlocker()),
		onResized: a.onCanvasResized,
	}

	reporter.ExtendBaseWidget(reporter)

	a.win.SetContent(reporter)

	// Apply the layout for the window's current size (a freshly shown window
	// may already be narrow, e.g. a phone in portrait).
	a.onCanvasResized(a.win.Canvas().Size())

	a.updateStatusBar()
}

// fieldMode returns the theme mode to render the gradient field in.
func (a *App) fieldMode() mode {
	if a.prism != nil {
		return a.prism.mode
	}

	return modeDark
}

// modeLabel returns the status-bar toggle label for the current theme mode.
func (a *App) modeLabel() string {
	if a.prism != nil && a.prism.mode == modeLight {
		return "Light mode"
	}

	return "Dark mode"
}

// toggleMode flips the Prism theme between the dark and light neutral sets,
// re-applies it, and re-renders the gradient field. UI thread.
func (a *App) toggleMode() {
	if a.prism == nil {
		return
	}

	if a.prism.mode == modeDark {
		a.prism.mode = modeLight
	} else {
		a.prism.mode = modeDark
	}

	a.fyneApp.Settings().SetTheme(a.prism)
	a.setModeButtonText()
	a.btnMode.SetIcon(a.modeIcon())
	a.refreshModeIndicators()
	a.updateField()
	a.refreshLog() // the level bars are raw colors; rebuild them for the new mode
	a.saveSettings()
}

// refreshModeIndicators updates the settings tab's (non-interactive) mode
// indicator to match the current theme mode. UI thread.
func (a *App) refreshModeIndicators() {
	if a.settingsModeIcon != nil {
		a.settingsModeIcon.SetResource(a.modeIcon())
	}

	if a.settingsModeLabel != nil {
		a.settingsModeLabel.SetText(a.modeLabel())
	}
}

// currentThemeName is the persisted form of the active theme mode.
func (a *App) currentThemeName() string {
	if a.prism != nil && a.prism.mode == modeLight {
		return client.ThemeLight
	}

	return client.ThemeDark
}

// saveSettings persists the current preferences (the theme mode) to
// settings.json in the data directory. Any thread.
func (a *App) saveSettings() {
	a.mu.Lock()

	store := a.settings

	a.mu.Unlock()

	if store == nil {
		return // not wired up (bare test app)
	}

	a.mu.Lock()

	keepAlive := a.keepAlive
	idleDisconnect := a.idleDisconnect
	idleMinutes := int(a.idleTimeout / time.Minute)
	reconnectSeconds := int(a.reconnectMax / time.Second)
	logEnabled := a.logEnabled
	logLevel := a.logMinLevel.String()
	logRetentionHours := int(a.logRetention / time.Hour)
	notifyMax := a.notifyMax
	notifyWindowMinutes := a.notifyWindowMinutes
	notifyDefaultSound := a.notifyDefaultSound
	notifyMuted := copyBoolMap(a.notifyMuted)
	notifyServiceSounds := copyStringMap(a.notifyServiceSounds)

	st := client.Settings{
		Theme:                     a.currentThemeName(),
		RequireVerified:           a.requireVerified,
		TrustIntroShown:           a.trustIntroShown,
		KeepAlive:                 &keepAlive,
		IdleDisconnect:            &idleDisconnect,
		IdleTimeoutMinutes:        &idleMinutes,
		ReconnectMaxSeconds:       &reconnectSeconds,
		LogEnabled:                &logEnabled,
		LogLevel:                  logLevel,
		LogRetentionHours:         &logRetentionHours,
		NotificationMaxPerWindow:  &notifyMax,
		NotificationWindowMinutes: &notifyWindowMinutes,
		NotificationMutedServices: notifyMuted,
		NotificationServiceSounds: notifyServiceSounds,
		NotificationDefaultSound:  notifyDefaultSound,
	}

	a.mu.Unlock()

	if err := store.Save(st); err != nil {
		a.logger.Printf("save settings: %v", err)
	}
}

// logFanout is the process-wide log destination. It forwards every line to the
// current logbook sink, which can be swapped when the data directory moves -
// sessions created earlier hold the same *log.Logger and follow the swap.
type logFanout struct {
	mu sync.Mutex
	w  io.Writer
}

func (f *logFanout) set(w io.Writer) {
	f.mu.Lock()
	f.w = w
	f.mu.Unlock()
}

func (f *logFanout) Write(p []byte) (int, error) {
	f.mu.Lock()
	w := f.w
	f.mu.Unlock()

	if w == nil {
		return len(p), nil
	}

	return w.Write(p)
}

// logLineWriter adapts an explicit *log.Logger (Options.Logger) to io.Writer
// for the console echo: each already-formatted line is printed as one entry.
type logLineWriter struct{ lg *log.Logger }

func (w logLineWriter) Write(p []byte) (int, error) {
	w.lg.Print(strings.TrimRight(string(p), "\n"))

	return len(p), nil
}

// repointLogbook switches the log history to dir (used when the user changes
// the data directory). The old history stays on disk where it was; the new
// directory's history is loaded, and every logger - including sessions that
// are already running - writes there from now on. UI thread.
func (a *App) repointLogbook(dir string) {
	old := a.logbook

	lb := logbook.Open(logbook.Options{
		Path:      filepath.Join(dir, "umbralink.log"),
		Retention: a.logRetention,
		Level:     a.logMinLevel,
		Enabled:   a.logEnabled,
	})

	a.logbook = lb

	if a.logFanout != nil {
		a.logFanout.set(lb.Sink(logbook.LevelAuto, a.logEcho))
	}

	if old != nil {
		old.Close()
	}

	a.logVersion = 0
	a.refreshLog()
}

// modeIcon returns the mode-toggle icon for the current theme mode
// (moon = dark, sun = light).
func (a *App) modeIcon() fyne.Resource {
	if a.prism != nil && a.prism.mode == modeLight {
		return laSunIcon()
	}

	return laMoonIcon()
}

// resizeReporter wraps the window's root content and reports its size to a
// callback whenever it is (re)sized. As the root content it is resized to the
// window size, which is how the app tracks resizes - Fyne's Canvas exposes no
// resize callback - so it can switch the compact (phone) layout on a narrow
// screen.
//
// It must be a real fyne.Widget (embedding widget.BaseWidget with a
// CreateRenderer), not a bare struct wrapping a CanvasObject: the canvas tree
// walker only descends into *fyne.Container and fyne.Widget nodes, so a bare
// wrapper would be painted (and hit-tested) as an empty leaf and the whole UI
// behind it would never render. The simple renderer hands layout, min size
// and refresh straight to the wrapped content, so it lays out exactly as the
// root content did without the wrapper.
type resizeReporter struct {
	widget.BaseWidget
	content   fyne.CanvasObject
	onResized func(fyne.Size)
}

func (r *resizeReporter) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(r.content)
}

func (r *resizeReporter) Resize(size fyne.Size) {
	r.BaseWidget.Resize(size)

	if r.onResized != nil {
		r.onResized(size)
	}
}

// onCanvasResized switches the app between the regular (wide) and compact
// (phone / portrait) layouts as the window width crosses narrowWidth, so a
// portrait phone gets a non-overflowing, usable UI. On Android the compact
// layout is the only one (the wide layout does not work properly on-device),
// so a wide screen or landscape orientation never switches it off. It is safe
// to call with a zero size (a not-yet-shown window): nothing is done until a
// real width arrives.
func (a *App) onCanvasResized(size fyne.Size) {
	if size.Width == 0 {
		return
	}

	a.updateOrientationGate(size)

	compact := platform.IsAndroid() || size.Width < narrowWidth

	if compact == a.compact {
		return
	}

	a.compact = compact
	a.applyCompact()
}

// applyCompact (re)renders the chrome that differs between the wide and the
// phone layouts: the brand mark is re-scaled and the mode toggle, the
// server-header buttons, every server row, and the my-service rows drop their
// button text to fit a narrow width, and the tab bar goes icon-only (five
// labeled tabs do not fit a phone). The settings tab's directory buttons are
// re-stacked (side by side wide, stacked on a phone). The data labels are
// already wrapping (which keeps them within any width), so only the fixed
// button rows, the tab bar and the brand need to change.
// UI thread.
func (a *App) applyCompact() {
	if a.brandIcon != nil {
		if a.compact {
			a.brandIcon.SetMinSize(fyne.NewSize(56, 56))
		} else {
			a.brandIcon.SetMinSize(fyne.NewSize(72, 72))
		}

		a.brandIcon.Refresh()
	}

	a.setModeButtonText()

	if a.compact {
		a.serversAddBtn.SetText("")
		a.serversQRBtn.SetText("")

		for _, item := range a.tabItems {
			// A zero-width space, not "": Fyne's mobile tab button puts the
			// icon ABOVE the label and reports a MinSize height of
			// iconSize - innerPadding when the label is EMPTY - shorter than
			// the icon itself, so the icon spills past the tab bar and
			// overlaps the divider line below it. A non-empty label makes the
			// button reserve the full icon + label height; a zero-width space
			// is non-empty yet invisible, so the tabs stay icon-only but keep
			// the icon inside the bar.
			item.Text = tabLabelSpacer
		}
	} else {
		a.serversAddBtn.SetText("Add server")
		a.serversQRBtn.SetText("Import QR")

		for i, item := range a.tabItems {
			item.Text = a.tabNames[i]
		}
	}

	a.appTabs.Refresh()

	a.refreshServersList()
	a.refreshSettingsTab()
	a.buildMyServicesList()
	a.refreshLogControls()
}

// setModeButtonText updates the mode-toggle button label for the current
// layout (icon-only in the compact layout, so it fits the narrow brand
// header). UI thread.
func (a *App) setModeButtonText() {
	if a.btnMode == nil {
		return
	}

	if a.compact {
		a.btnMode.SetText("")
	} else {
		a.btnMode.SetText(a.modeLabel())
	}
}

// updateField re-renders the DDS 5-layer gradient field and repaints the
// full-bleed backdrop image. UI thread.
func (a *App) updateField() {
	if a.field == nil {
		return
	}

	a.field.Image = fieldImage(a.fieldMode(), fieldRenderW, fieldRenderH)
	a.field.Refresh()
}

func (a *App) updateStatusBar() {
	a.mu.Lock()

	st := a.status
	reconnecting := a.reconnecting
	reconnectText := a.reconnectStatusTextLocked()

	connected := a.cl != nil && a.status.Connected

	// The name comes from the client's identity, not from st.Detail: the
	// periodic RTT statuses overwrite Detail, and only the identity name
	// belongs in "Connected as …".
	clName := ""

	if a.cl != nil {
		clName = a.cl.Name()
	}

	a.mu.Unlock()

	// While a lost session is being retried the status bar owns that message:
	// a late "disconnected" status from the dead session must not overwrite
	// it.
	if reconnecting {
		a.statusBar.SetText(reconnectText)

		return
	}

	name := "Not connected"

	if connected {
		if clName != "" {
			name = "Connected as " + clName
		} else {
			name = "Connected as " + st.Detail
		}
	}

	rtt := ""

	// Hidden when the rounded value is 0 (sub-25ms) - "rtt 0s" reads as a
	// bug.
	if connected {
		if r := st.RTT.Round(50 * time.Millisecond); r > 0 {
			rtt = fmt.Sprintf(" · rtt %s", r)
		}
	}

	a.statusBar.SetText(name + rtt)
}

// --- connection lifecycle -------------------------------------------------

func (a *App) selectedEntry() *client.ServerEntry {
	a.mu.Lock()

	defer a.mu.Unlock()

	if a.selIdx < 0 || a.selIdx >= len(a.entries) {
		return nil
	}

	e := a.entries[a.selIdx]

	return &e
}

// connect starts a connection to the selected server. Only one session can
// be active or in progress at a time (see the connecting flag): while a
// dial is underway the other servers' Connect buttons stay disabled.
func (a *App) connect() {
	a.mu.Lock()

	busy := a.cl != nil || a.connecting || a.reconnecting || a.keeper != nil

	a.mu.Unlock()

	if busy {
		return
	}

	// selectedEntry takes a.mu itself (the mutex is not reentrant), so the
	// check above must not be done while holding it.
	entry := a.selectedEntry()

	if entry == nil {
		dialogShowInfo(a.win, "No server selected", "Select a server from the list first.")
		return
	}

	a.mu.Lock()
	a.connecting = true
	// An explicit connect clears the "the user stopped it" / "it went idle"
	// state, so the session is supervised normally again.
	a.userDisconnected = false
	a.lastStopIdle = false
	a.mu.Unlock()

	a.setBars("Connecting to " + entry.Name + "…")

	go a.doConnect(entry)
}

// setConnecting updates the in-progress flag and re-renders the server list
// (which disables the other Connect buttons while a session is active or in
// progress). Any thread.
func (a *App) setConnecting(v bool) {
	a.mu.Lock()
	a.connecting = v
	a.mu.Unlock()
	fyne.Do(a.refreshServersList)
}

func (a *App) doConnect(entry *client.ServerEntry) {
	// Identity unlocking may show dialogs, which must run on the UI thread;
	// the result arrives back asynchronously.
	fyne.Do(func() {
		a.promptIdentity(func(id *client.Identity, err error) {
			if err != nil {
				a.setConnecting(false)
				a.setBars("Identity error: " + err.Error())
				return
			}

			if id == nil { // cancelled
				a.setConnecting(false)
				a.setBars("Not connected")
				return
			}

			if a.opts.Name != "" {
				id.Name = a.opts.Name
			}

			go a.startClient(entry, id, false)
		})
	})
}

// startClient dials the server and establishes the session (any thread).
// quiet suppresses the failure dialogs: the automatic foreground reconnect
// reports a transient failure in the status bar only.
func (a *App) startClient(entry *client.ServerEntry, id *client.Identity, quiet bool) {
	// Clear the in-progress flag on every exit path; on success a.cl keeps
	// the app busy.
	defer a.setConnecting(false)

	a.mu.Lock()
	a.sessionGen++
	gen := a.sessionGen
	a.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	cl, err := a.dialSession(ctx, entry, id, gen)
	cancel()

	if err != nil {
		a.mu.Lock()
		if a.sessionGen == gen {
			a.lastConnectErr = err
		}
		a.mu.Unlock()
		a.reportConnectFailure(err, quiet)

		return
	}

	a.mu.Lock()

	if a.sessionGen != gen || a.userDisconnected {
		a.mu.Unlock()
		cl.Close()
		return
	}

	a.cl = cl
	a.connected = entry
	a.identity = id
	a.sessionEntry = entry
	a.status = client.Status{Connected: true, Detail: id.Name}
	a.reconnecting = false
	a.reconnectAttempt = 0
	a.reconnectDelay = 0
	a.lastStopIdle = false
	a.userDisconnected = false
	a.activeDial = nil
	a.mu.Unlock()

	// Keep the session alive in the background (Android wake lock + battery
	// exemption + foreground service; no-op elsewhere) and enable the idle
	// cutoff only if the app is already backgrounded.
	a.keepSessionAlive(id.Name)
	a.applyIdlePolicyTo(cl)

	// Supervise the session: automatic reconnection after a network drop and
	// the idle power-saving cutoff.
	k := client.NewKeeper(client.KeeperOptions{
		Dial: func(ctx context.Context) (*client.Client, error) {
			return a.dialSession(ctx, entry, id, gen)
		},
		KeepAlive:     a.keepAliveEnabled,
		IdleTimeout:   a.backgroundIdleTimeout,
		MaxRetryDelay: a.currentReconnectMax,
		Callbacks: client.KeeperCallbacks{
			OnConnected: func(ncl *client.Client) {
				a.onReconnected(gen, entry, id, ncl)
			},
			OnReconnecting: func(attempt int, delay time.Duration, cause error) {
				a.onReconnecting(gen, id, attempt, delay, cause)
			},
			OnStopped: func(reason error, idle bool) {
				a.onSessionStopped(gen, reason, idle)
			},
		},
		Logger: a.logger,
	})

	a.mu.Lock()

	if a.sessionGen != gen || a.userDisconnected {
		a.mu.Unlock()
		k.Stop()
		cl.Close()
		return
	}

	a.keeper = k
	a.mu.Unlock()

	k.Attach(cl)

	fyne.Do(func() {
		a.updateStatusBar()
		a.refreshServersList()
		a.rebuildServicesTab()
	})

	a.logger.Printf("connected to %s as %s", entry.Addr(), id.Name)
}

// dialSession builds and connects one client session. It is used for the
// initial dial and for every automatic reconnect (each attempt gets a fresh
// transport).
func (a *App) dialSession(ctx context.Context, entry *client.ServerEntry, id *client.Identity, gen int) (*client.Client, error) {
	a.mu.Lock()

	tlsOpts := security.ClientTLSOptions{
		Pin:        entry.Pin,
		Insecure:   entry.Insecure,
		CAFile:     a.opts.CAFile,
		ServerName: a.opts.ServerName,
	}

	mySvcs := a.mySvcs
	requireVerified := a.requireVerified
	trust := a.trust
	a.serviceConfigStates = nil
	a.serviceConfigStatusKnown = false
	a.serverConfigStatusSupport = false
	// A reconnect may run while the app is backgrounded, so the session is
	// created with the idle cutoff already active in that state.
	idle := a.clientIdleTimeoutLocked()

	a.mu.Unlock()

	tlsCfg, err := security.ClientTLSOptionsToConfig(tlsOpts)

	if err != nil {
		return nil, err
	}

	var cl *client.Client

	cl = client.New(client.Options{
		Host:            entry.Host,
		Port:            entry.EffectivePort(),
		Path:            entry.EffectivePath(),
		Identity:        id,
		TLS:             tlsCfg,
		Services:        mySvcs,
		ServiceAddr:     "",
		Logger:          a.logger,
		Trust:           trust,
		IdleTimeout:     idle,
		RequireVerified: requireVerified,
		Callbacks: client.Callbacks{
			OnStatus: func(st client.Status) {
				a.mu.Lock()

				if a.sessionGen != gen || (a.cl != nil && a.cl != cl) || (a.cl == nil && a.activeDial != cl) {
					a.mu.Unlock()

					return
				}

				// A "disconnected" status from a session that is already gone
				// (the keeper has moved on, or it was stopped) must not
				// overwrite the final "disconnected to save power" / error
				// message: the teardown's status callback races the keeper's
				// outcome callback.
				if !st.Connected && a.cl == nil {
					a.mu.Unlock()

					return
				}

				a.status = st

				a.mu.Unlock()
				fyne.Do(a.updateStatusBar)
			},
			OnTopology: func(top protocol.Topology) {
				a.mu.Lock()

				if a.sessionGen != gen || (a.cl != nil && a.cl != cl) || (a.cl == nil && a.activeDial != cl) {
					a.mu.Unlock()

					return
				}

				a.topo = top
				a.mu.Unlock()
				fyne.Do(func() {
					a.rebuildServicesTab()
					a.checkPeerTrust()
				})
			},
			OnServiceStatus: func(st protocol.ServiceStatus) {
				a.mu.Lock()

				if a.sessionGen != gen || (a.cl != nil && a.cl != cl) || (a.cl == nil && a.activeDial != cl) {
					a.mu.Unlock()

					return
				}

				a.svcStatus[st.Peer+"/"+st.Service] = st.Reachable
				a.mu.Unlock()
				fyne.Do(a.rebuildServicesTab)
			},
			OnServiceNotification: func(n protocol.ServiceNotification) {
				a.handleServiceNotification(n)
			},
			OnServiceConfigStatus: func(st protocol.ServiceConfigStatus) {
				a.mu.Lock()

				if a.sessionGen != gen || (a.cl != nil && a.cl != cl) || (a.cl == nil && a.activeDial != cl) {
					a.mu.Unlock()

					return
				}

				states := make(map[string]protocol.ServiceConfigState, len(st.Services))

				for _, s := range st.Services {
					states[s.Name] = s
				}

				a.serviceConfigStates = states
				a.serviceConfigStatusKnown = true
				a.serverConfigStatusSupport = true

				a.mu.Unlock()
				fyne.Do(func() {
					a.buildMyServicesList()
					a.updateStatusBar()
				})
			},
		},
	})

	a.mu.Lock()

	if a.sessionGen == gen {
		a.activeDial = cl
	}

	a.mu.Unlock()

	if err := cl.Connect(ctx); err != nil {
		a.mu.Lock()

		if a.activeDial == cl {
			a.activeDial = nil
		}

		a.mu.Unlock()

		return nil, err
	}

	support := cl.ServerSupportsServiceConfigRequests()

	a.mu.Lock()

	if a.sessionGen == gen {
		a.serverConfigStatusSupport = support

		if !support {
			a.serviceConfigStates = nil
			a.serviceConfigStatusKnown = false
		}
	}

	a.mu.Unlock()
	fyne.Do(a.buildMyServicesList)

	return cl, nil
}

// reportConnectFailure presents a failed dial: the awaiting-approval key ID
// and a full error detail go into modals; quiet attempts only set the status
// bar.
func (a *App) reportConnectFailure(err error, quiet bool) {
	if errors.Is(err, client.ErrAwaitingApproval) {
		// The user must act (tell the admin the key ID), so the full message
		// goes into a modal with a copyable key ID - the status bar is one
		// truncated line and would cut the key ID off.
		keyID, _ := client.AwaitingKeyID(err)
		a.setBars("Join request recorded - see the dialog")
		fyne.Do(func() {
			showJoinRequestModal(a.win, keyID, func() {
				a.setBars("Key ID copied to the clipboard")
			})
		})

		return
	}

	if quiet {
		a.setBars("Connection failed: " + err.Error())

		return
	}

	// The full error (often a long TLS detail string) is only readable in a
	// modal; the status bar keeps the short summary.
	a.setBars("Connection failed - see the dialog")
	fyne.Do(func() {
		showErrorModal(a.win, "Connection failed", err.Error(), nil)
	})
}

// disconnect ends the active session (or cancels an in-progress reconnect).
// UI thread.
func (a *App) disconnect() {
	a.stopSession()

	fyne.Do(func() {
		a.setBars("Not connected")
		a.updateStatusBar()
		a.refreshServersList()
		a.rebuildServicesTab()
	})
}

// stopSession tears the session down and releases the background keep-alive
// resources without updating the UI (callers do that on the UI thread). Any
// thread.
func (a *App) stopSession() {
	a.mu.Lock()

	k := a.keeper
	cl := a.cl

	a.keeper = nil
	a.cl = nil
	a.connected = nil
	a.reconnecting = false
	a.reconnectAttempt = 0
	a.reconnectDelay = 0
	a.userDisconnected = true
	a.lastStopIdle = false
	a.svcStatus = make(map[string]bool)
	a.serviceConfigStates = nil
	a.serviceConfigStatusKnown = false
	a.serverConfigStatusSupport = false
	a.activeDial = nil
	// Invalidate any in-flight keeper callback.
	a.sessionGen++

	a.mu.Unlock()

	if k != nil {
		k.Stop()
	} else if cl != nil {
		cl.Close()
	}

	a.releaseBackground()
}

// setBars updates the status bar from any goroutine.
func (a *App) setBars(s string) {
	fyne.Do(func() { a.statusBar.SetText(s) })
}

// announceMyServices pushes the current "my services" list to the server.
func (a *App) announceMyServices() {
	a.mu.Lock()

	cl := a.cl

	svcs := a.mySvcs

	a.mu.Unlock()

	if cl == nil {
		return
	}

	if err := cl.SendServiceAnnounce(svcs); err != nil {
		a.logger.Printf("announce: %v", err)
	}
}

// refreshServersList re-renders the saved-server list (each row recomputes
// its own connect/edit/delete state). UI thread.
func (a *App) refreshServersList() {
	if a.serversList != nil {
		a.serversList.Refresh()
	}
}

// rebuildServicesTab re-renders the service views: the other members'
// services (the Services tab) and this client's own (the My services tab,
// whose rows also show the reachability the client probes locally). UI
// thread.
func (a *App) rebuildServicesTab() {
	a.mu.Lock()

	top := a.topo

	mySvcs := a.mySvcs

	svcStatus := make(map[string]bool, len(a.svcStatus))

	for k, v := range a.svcStatus {
		svcStatus[k] = v
	}

	name := ""

	if a.cl != nil {
		name = a.cl.Name()
	}

	a.mu.Unlock()

	a.rebuildServicesContent(name, top, svcStatus)
	a.renderMyServicesList(mySvcs, name, svcStatus)
}
