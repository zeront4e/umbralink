package platform

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAuditUserOwned covers the ownership check the GUI uses to trust the
// data-directory pointer: an existing file of the current user is owned, and
// a missing path is reported as an error (not as "someone else's", so the
// caller can distinguish "absent" from "foreign").
func TestAuditUserOwned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")

	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	owned, err := UserOwned(path)

	if err != nil || !owned {
		t.Fatalf("UserOwned(own file) = %v, %v; want true, nil", owned, err)
	}

	_, err = UserOwned(filepath.Join(t.TempDir(), "missing"))

	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("UserOwned(missing) err = %v; want os.ErrNotExist", err)
	}
}

// TestExecOutputForError proves that chatty shell output (e.g. the Android
// activity manager's multi-KB Java stack trace on a failed `am start`) is
// collapsed and capped, so it cannot flood a user-facing message.
func TestExecOutputForError(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		if got := execOutputForError(nil); got != "" {
			t.Errorf("execOutputForError(nil) = %q, want empty", got)
		}
	})

	t.Run("whitespace only", func(t *testing.T) {
		if got := execOutputForError([]byte("   \n\t  ")); got != "" {
			t.Errorf("execOutputForError(whitespace) = %q, want empty", got)
		}
	})

	t.Run("folds whitespace runs", func(t *testing.T) {
		got := execOutputForError([]byte("Error:\n\n  at com.android.server.am.Foo.bar(Foo.java:1)\n\tat baz\n"))
		want := "Error: at com.android.server.am.Foo.bar(Foo.java:1) at baz"
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("short output passes through", func(t *testing.T) {
		in := "launch failed: activity not found"
		if got := execOutputForError([]byte(in)); got != in {
			t.Errorf("got %q, want %q", got, in)
		}
	})

	t.Run("long output is capped", func(t *testing.T) {
		// A realistic AMS-style stack trace: well over the limit.
		line := "at com.android.server.am.ActivityManagerService.onTransact(ActivityManagerService.java:9999) "
		in := strings.Repeat(line, 50)

		got := execOutputForError([]byte(in))

		if !strings.HasSuffix(got, "…") {
			t.Errorf("long output not marked truncated: %q", got[len(got)-10:])
		}

		// The cap is on the collapsed string; the trailing ellipsis is added
		// on top, so the result must be just over the limit, never huge.
		if len(got) > execOutputLimit+3 {
			t.Errorf("output length = %d, want <= %d (limit + ellipsis)", len(got), execOutputLimit+3)
		}

		if len(got) < execOutputLimit {
			t.Errorf("output length = %d, want the full %d before truncating", len(got), execOutputLimit)
		}
	})
}
