package config

import (
	"log"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// FileWatcher watches a configuration file (by watching its directory, which
// also catches atomic replace/rename writes) and invokes onChange with the
// new raw bytes. Events are debounced so bursts of editor writes collapse
// into a single callback. The callback runs serially on the watcher goroutine,
// and Stop waits for any in-flight callback to return.
type FileWatcher struct {
	path     string
	onChange func()
	stop     chan struct{}
	done     chan struct{}
	stopOnce sync.Once
}

// NewFileWatcher starts watching path. onChange must be quick; heavy work
// should be spawned by the caller. The watcher stops when stop is called.
func NewFileWatcher(path string, onChange func(), logger *log.Logger) (*FileWatcher, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	fw := &FileWatcher{
		path:     path,
		onChange: onChange,
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}

	dir := filepath.Dir(path)
	if err := watcher.Add(dir); err != nil {
		watcher.Close()
		return nil, err
	}

	go fw.run(watcher, logger)
	return fw, nil
}

// Stop terminates the watcher. It is safe to call more than once (and from
// multiple goroutines): the stop channel is closed exactly once.
func (fw *FileWatcher) Stop() {
	fw.stopOnce.Do(func() {
		close(fw.stop)
	})
	<-fw.done
}

const (
	// debounceWindow is the pause between the last file event and the reload
	// callback.
	debounceWindow = 150 * time.Millisecond
	// maxDebounceWait bounds the total wait for one burst of events: with a
	// pure reset-on-every-event debounce, a continuous event stream would
	// postpone the reload forever.
	maxDebounceWait = 5 * time.Second
)

func (fw *FileWatcher) run(watcher *fsnotify.Watcher, logger *log.Logger) {
	defer close(fw.done)
	defer watcher.Close()

	var (
		timer      *time.Timer
		timerC     <-chan time.Time
		pending    bool
		burstStart time.Time
	)

	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			timerC = nil
		}
	}

	defer stopTimer()

	name := filepath.Base(fw.path)

	for {
		select {
		case <-fw.stop:
			return
		case <-timerC:
			timer = nil
			timerC = nil
			pending = false
			fw.onChange()
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}

			if filepath.Base(event.Name) != name {
				continue
			}

			if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) == 0 {
				continue
			}

			if !pending {
				pending = true
				burstStart = time.Now()
			}

			delay := debounceWindow

			if wait := time.Since(burstStart) + debounceWindow; wait > maxDebounceWait {
				delay = maxDebounceWait - time.Since(burstStart)

				if delay < 0 {
					delay = 0
				}
			}

			stopTimer()
			timer = time.NewTimer(delay)
			timerC = timer.C
		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}

			if logger != nil {
				logger.Printf("config watcher: %v", err)
			}
		}
	}
}
