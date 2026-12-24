// Package notify shows native desktop/mobile notifications with a custom
// title, message, icon and sound. It has no dependency on Fyne so both the
// GUI and headless clients can use it.
//
// The package is deliberately stateless with respect to application concepts
// such as services, users, muting or rate limiting: callers resolve those and
// pass concrete notification data to Show.
package notify

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// Notification content limits.
const (
	// MaxTitleRunes bounds the notification title.
	MaxTitleRunes = 200
	// MaxMessageRunes bounds the notification message.
	MaxMessageRunes = 2000
)

// Errors returned by Show.
var (
	// ErrInvalid marks invalid notification input (empty/oversized fields or
	// an invalid icon/sound file).
	ErrInvalid = errors.New("notify: invalid notification")
	// ErrUnsupported marks a host with no usable notification environment.
	ErrUnsupported = errors.New("notify: notifications are not supported on this host")
	// ErrPermissionDenied marks a host where notification permission is denied.
	ErrPermissionDenied = errors.New("notify: notification permission denied")
	// ErrDisabled marks a host where notifications are disabled by the user or OS.
	ErrDisabled = errors.New("notify: notifications are disabled for umbralink")
)

//go:embed assets/icon.png
var defaultIconPNG []byte

// Request is one notification to display.
type Request struct {
	// Title is the notification title (required).
	Title string
	// Message is the optional notification body.
	Message string
	// IconPNG is an optional PNG icon. Nil/empty uses the umbralink default.
	IconPNG []byte
	// Sound is an optional WAV, OGG Vorbis or MP3 payload. Nil/empty asks
	// the platform for its default notification sound.
	Sound []byte
	// ClickURL is an optional absolute URL (e.g. https://... or myapp://...)
	// opened when the notification is activated by the user.
	ClickURL string
}

// Options configures a Notifier.
type Options struct {
	// WorkDir is where prepared icon/sound files are cached. Empty uses a
	// temporary directory (on Android the fixed app-private media directory
	// is always used because the notification content provider serves it).
	WorkDir string
	// Logger receives warnings (e.g. unsupported host or failed sound
	// playback). Nil uses the standard logger.
	Logger *log.Logger
	// DefaultIconPNG overrides the embedded umbralink icon used when a
	// Request has no IconPNG.
	DefaultIconPNG []byte
}

// Notifier displays notifications through the platform backend.
type Notifier struct {
	workDir     string
	logger      *log.Logger
	defaultIcon []byte

	showMu sync.Mutex
	nextID uint64

	// linux activation state: notification id -> click URL.
	linkOnce  sync.Once
	clickMu   sync.Mutex
	clickURLs map[uint32]string
}

// prepared is a validated request with stable cache file paths.
type prepared struct {
	title         string
	message       string
	iconPNG       []byte
	smallIconPNG  []byte
	iconPath      string
	smallIconPath string

	soundData []byte
	soundExt  string
	soundPath string
	soundPCM  []byte // stereo 44.1 kHz int16 LE for desktop playback

	clickURL string
}

// New creates a Notifier. It never fails: problems with an overridden
// default icon or the work directory are reported when Show runs.
func New(opts Options) *Notifier {
	logger := opts.Logger

	if logger == nil {
		logger = log.Default()
	}

	dir := resolveWorkDir(opts.WorkDir)

	if dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
	}

	icon := opts.DefaultIconPNG

	if len(icon) == 0 {
		icon = defaultIconPNG
	}

	return &Notifier{
		workDir:     dir,
		logger:      logger,
		defaultIcon: icon,
	}
}

// WorkDir returns the media cache/work directory used by the notifier.
func (n *Notifier) WorkDir() string {
	return n.workDir
}

// Show validates and displays one notification.
func (n *Notifier) Show(req Request) error {
	n.showMu.Lock()
	defer n.showMu.Unlock()

	p, err := n.prepare(req)

	if err != nil {
		return err
	}

	return n.showPlatform(p)
}

func (n *Notifier) warnf(format string, args ...any) {
	n.logger.Printf("warning: notification: "+format, args...)
}

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

func (n *Notifier) prepare(req Request) (*prepared, error) {
	title := strings.TrimSpace(req.Title)

	if title == "" {
		return nil, invalidf("title is required")
	}

	if utf8.RuneCountInString(title) > MaxTitleRunes {
		return nil, invalidf("title too long (%d > %d characters)",
			utf8.RuneCountInString(title), MaxTitleRunes)
	}

	if utf8.RuneCountInString(req.Message) > MaxMessageRunes {
		return nil, invalidf("message too long (%d > %d characters)",
			utf8.RuneCountInString(req.Message), MaxMessageRunes)
	}

	if n.workDir == "" {
		return nil, errors.New("notify: no work directory available")
	}

	iconData := req.IconPNG

	if len(iconData) == 0 {
		iconData = n.defaultIcon
	}

	iconData, err := validateIcon(iconData)

	if err != nil {
		return nil, invalidf("%v", err)
	}

	smallIcon, err := silhouettePNG(iconData)

	if err != nil {
		return nil, invalidf("%v", err)
	}

	iconsDir := filepath.Join(n.workDir, "icons")
	soundsDir := filepath.Join(n.workDir, "sounds")

	if err := os.MkdirAll(iconsDir, 0o700); err != nil {
		return nil, fmt.Errorf("notify: create icon cache: %w", err)
	}

	iconHash := sha256Hex(iconData)
	iconPath := filepath.Join(iconsDir, iconHash+".png")
	smallIconPath := filepath.Join(iconsDir, iconHash+".small.png")

	if err := writeFileIfMissing(iconPath, iconData); err != nil {
		return nil, fmt.Errorf("notify: cache icon: %w", err)
	}

	if err := writeFileIfMissing(smallIconPath, smallIcon); err != nil {
		return nil, fmt.Errorf("notify: cache small icon: %w", err)
	}

	pruneDir(iconsDir, 64, ".png")

	clickURL := strings.TrimSpace(req.ClickURL)

	if err := ValidateClickURL(clickURL); err != nil {
		n.warnf("ignoring invalid notification click URL: %v", err)
		clickURL = ""
	}

	p := &prepared{
		title:         title,
		message:       req.Message,
		iconPNG:       iconData,
		smallIconPNG:  smallIcon,
		iconPath:      iconPath,
		smallIconPath: smallIconPath,
		clickURL:      clickURL,
	}

	if len(req.Sound) > 0 {
		kind, pcm, err := decodeSound(req.Sound)

		if err != nil {
			return nil, invalidf("%v", err)
		}

		if err := os.MkdirAll(soundsDir, 0o700); err != nil {
			return nil, fmt.Errorf("notify: create sound cache: %w", err)
		}

		soundHash := sha256Hex(req.Sound)
		soundPath := filepath.Join(soundsDir, soundHash+"."+kind)

		if err := writeFileIfMissing(soundPath, req.Sound); err != nil {
			return nil, fmt.Errorf("notify: cache sound: %w", err)
		}

		// Android channels keep their content URI for the lifetime of the
		// install, so sound files must stay around there. On desktop the
		// cache is bounded.
		if runtime.GOOS != "android" {
			pruneSounds(soundsDir, 64)
		}

		p.soundData = req.Sound
		p.soundExt = kind
		p.soundPath = soundPath
		p.soundPCM = pcm
	}

	return p, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func writeFileIfMissing(path string, data []byte) error {
	if st, err := os.Stat(path); err == nil && !st.IsDir() && st.Size() == int64(len(data)) {
		return nil
	}

	dir := filepath.Dir(path)

	f, err := os.CreateTemp(dir, ".notify-*.tmp")

	if err != nil {
		return err
	}

	tmp := f.Name()

	defer func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}()

	if err := f.Chmod(0o600); err != nil {
		return err
	}

	if _, err := f.Write(data); err != nil {
		return err
	}

	if err := f.Close(); err != nil {
		return err
	}

	return os.Rename(tmp, path)
}

func pruneDir(dir string, keep int, suffix string) {
	entries, err := os.ReadDir(dir)

	if err != nil || len(entries) <= keep {
		return
	}

	type fileInfo struct {
		name string
		mod  int64
	}

	files := make([]fileInfo, 0, len(entries))

	for _, e := range entries {
		if e.IsDir() || (suffix != "" && !strings.HasSuffix(e.Name(), suffix)) {
			continue
		}

		info, err := e.Info()

		if err != nil {
			continue
		}

		files = append(files, fileInfo{name: e.Name(), mod: info.ModTime().UnixNano()})
	}

	if len(files) <= keep {
		return
	}

	sort.Slice(files, func(i, j int) bool { return files[i].mod > files[j].mod })

	for _, f := range files[keep:] {
		_ = os.Remove(filepath.Join(dir, f.name))
	}
}

func pruneSounds(dir string, keep int) {
	pruneDir(dir, keep, "")
}
