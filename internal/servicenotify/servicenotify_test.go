package servicenotify

import (
	"encoding/base64"
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/notify"
	"github.com/zeront4e/umbralink/internal/protocol"
)

type fakeShower struct {
	reqs []notify.Request
	err  error
}

func (f *fakeShower) Show(r notify.Request) error {
	f.reqs = append(f.reqs, r)
	return f.err
}

func discardLogger() *log.Logger { return log.New(io.Discard, "", 0) }

func TestHandleMuteRateLimitAndSoundPrecedence(t *testing.T) {
	dir := t.TempDir()
	sound, err := os.ReadFile(filepath.Join("..", "notify", "testdata", "tone.wav"))

	if err != nil {
		t.Fatal(err)
	}

	servicePath := filepath.Join(dir, "service.wav")
	defaultPath := filepath.Join(dir, "default.wav")

	if err := os.WriteFile(servicePath, sound, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(defaultPath, sound, 0o600); err != nil {
		t.Fatal(err)
	}

	shower := &fakeShower{}
	logger := discardLogger()
	m := New(shower, logger, Settings{
		MaxPerWindow:      2,
		Window:            time.Minute,
		Muted:             map[string]bool{"a/muted": true},
		DefaultSoundPath:  defaultPath,
		ServiceSoundPaths: map[string]string{"a/web": servicePath},
	})

	// Muted service is dropped.
	m.Handle(protocol.ServiceNotification{Owner: "a", Service: "muted", Message: "x"})

	if len(shower.reqs) != 0 {
		t.Fatalf("muted notification shown: %+v", shower.reqs)
	}

	serviceSoundB64 := base64.StdEncoding.EncodeToString([]byte("not-a-valid-service-sound"))

	// Per-service local override wins over the service-provided sound.
	m.Handle(protocol.ServiceNotification{Owner: "a", Service: "web", Message: "one", Sound: serviceSoundB64})

	if len(shower.reqs) != 1 {
		t.Fatalf("got %d notifications, want 1", len(shower.reqs))
	}

	if got := shower.reqs[0]; got.Title != "web" || got.Message != "one" || len(got.Sound) == 0 {
		t.Fatalf("unexpected request: %+v", got)
	}

	// Global local sound applies when there is no per-service override.
	m.Handle(protocol.ServiceNotification{Owner: "b", Service: "api", Message: "two"})

	if len(shower.reqs) != 2 || len(shower.reqs[1].Sound) == 0 {
		t.Fatalf("global local sound not applied: %+v", shower.reqs)
	}

	// Third notification in the same window is rate-limited.
	m.Handle(protocol.ServiceNotification{Owner: "b", Service: "api", Message: "three"})

	if len(shower.reqs) != 2 {
		t.Fatalf("rate limit not applied: got %d", len(shower.reqs))
	}
}

func TestHandlePassesNotificationURL(t *testing.T) {
	shower := &fakeShower{}
	m := New(shower, discardLogger(), Settings{MaxPerWindow: 10, Window: time.Minute})

	m.Handle(protocol.ServiceNotification{
		Owner:           "a",
		Service:         "web",
		Message:         "click me",
		NotificationURL: "myapp://xyz",
	})

	if len(shower.reqs) != 1 || shower.reqs[0].ClickURL != "myapp://xyz" {
		t.Fatalf("click URL not passed through: %+v", shower.reqs)
	}
}

func TestUpdatePrefersServiceSoundOverOSDefault(t *testing.T) {
	sound, err := os.ReadFile(filepath.Join("..", "notify", "testdata", "tone.ogg"))

	if err != nil {
		t.Fatal(err)
	}

	shower := &fakeShower{}
	m := New(shower, discardLogger(), Settings{MaxPerWindow: 10, Window: time.Minute})

	m.Handle(protocol.ServiceNotification{
		Owner:   "a",
		Service: "web",
		Message: "hello",
		Sound:   base64.StdEncoding.EncodeToString(sound),
	})

	if len(shower.reqs) != 1 || len(shower.reqs[0].Sound) != len(sound) {
		t.Fatalf("service sound not used: %+v", shower.reqs)
	}

	// Invalid service sound falls back to no custom sound (OS default).
	shower.reqs = nil
	m.Handle(protocol.ServiceNotification{Owner: "a", Service: "web", Message: "hello2", Sound: "!!!"})

	if len(shower.reqs) != 1 || len(shower.reqs[0].Sound) != 0 {
		t.Fatalf("invalid service sound not ignored: %+v", shower.reqs)
	}
}
