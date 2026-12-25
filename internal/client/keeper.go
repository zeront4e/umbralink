package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log"
	"math/rand"
	"os"
	"sync"
	"time"

	"github.com/zeront4e/umbralink/internal/security"
)

// Reconnection timing bounds. The first retry happens quickly (a short blip
// should be invisible), then the delay doubles up to MaxRetryDelay. The cap
// keeps the retries cheap on battery: one dial every 30 seconds by default,
// instead of a tight hammering loop. The defaults double as the GUI defaults
// (see Settings.ReconnectMaxDelay).
const (
	DefaultReconnectMaxDelay = 30 * time.Second
	minReconnectMaxDelay     = 1 * time.Second
	maxReconnectMaxDelay     = 10 * time.Minute
)

// backoffDelay returns the delay before reconnect attempt n (0-based): 1s, 2s,
// 4s, ... capped at max, with a little jitter so a fleet of phones coming back
// from the same outage does not reconnect in lockstep.
func backoffDelay(attempt int, max time.Duration) time.Duration {
	if max <= 0 {
		max = DefaultReconnectMaxDelay
	}

	if max < minReconnectMaxDelay {
		max = minReconnectMaxDelay
	}

	base := minReconnectMaxDelay

	for i := 0; i < attempt && base < max; i++ {
		base *= 2
	}

	if base > max {
		base = max
	}

	// ±10% jitter.
	jitter := time.Duration(rand.Int63n(int64(base)/5+1)) - base/10

	delay := base + jitter

	if delay < minReconnectMaxDelay {
		delay = minReconnectMaxDelay
	}

	if delay > max {
		delay = max
	}

	return delay
}

// IsPermanentError reports whether err is a refusal that reconnecting cannot
// fix: the server rejected the client (invalid/expired key, wrong path, HTTP
// auth refusal), the client is awaiting admin approval (it must be approved
// first), or the TLS certificate could not be verified (a pin/CA mismatch will
// not change by retrying). Everything else (dial failures, timeouts, resets,
// server overload) is treated as transient.
func IsPermanentError(err error) bool {
	if err == nil {
		return false
	}

	if errors.Is(err, ErrAwaitingApproval) || errors.Is(err, ErrRejected) {
		return true
	}

	var pinErr *security.PinMismatchError

	if errors.As(err, &pinErr) {
		return true
	}

	var certErr *tls.CertificateVerificationError

	if errors.As(err, &certErr) {
		return true
	}

	var unknownAuthority x509.UnknownAuthorityError

	if errors.As(err, &unknownAuthority) {
		return true
	}

	var hostname x509.HostnameError

	if errors.As(err, &hostname) {
		return true
	}

	var invalid x509.CertificateInvalidError

	if errors.As(err, &invalid) {
		return true
	}

	return false
}

// KeeperCallbacks receives the Keeper's session lifecycle events. Every
// callback runs on the keeper's own goroutine, never on the UI thread.
type KeeperCallbacks struct {
	// OnConnected is called when a reconnection succeeded, with the fresh
	// session. It is not called for the initial session passed to Attach.
	OnConnected func(cl *Client)
	// OnReconnecting is called before each retry, with the 1-based attempt
	// number, the delay about to elapse, and the error that ended the last
	// attempt.
	OnReconnecting func(attempt int, delay time.Duration, err error)
	// OnStopped is called once when reconnection stops: idle is true when it
	// stopped because the link was idle beyond the timeout (power saving),
	// false for a permanent rejection or a disabled keep-alive.
	OnStopped func(reason error, idle bool)
}

// KeeperOptions configures a Keeper.
type KeeperOptions struct {
	// Dial establishes and authenticates a new session. Required. The Keeper
	// calls it for every reconnection attempt with a bounded context.
	Dial func(ctx context.Context) (*Client, error)
	// KeepAlive reports whether automatic reconnection is enabled at this
	// moment (nil = enabled). It is consulted on every decision, so toggling
	// the setting takes effect during an outage.
	KeepAlive func() bool
	// IdleTimeout reports the current idle timeout (nil or <= 0 = no limit).
	// While disconnected, the Keeper gives up once the link has been inactive
	// that long: a phone that lost its network in a tunnel should not keep
	// waking the radio for hours.
	IdleTimeout func() time.Duration
	// MaxRetryDelay reports the delay cap between attempts (nil or <= 0 =
	// DefaultReconnectMaxDelay). It is read before every attempt, so a
	// changed setting applies to an outage in progress.
	MaxRetryDelay func() time.Duration
	// Callbacks receives lifecycle events.
	Callbacks KeeperCallbacks
	// Logger overrides the log destination.
	Logger *log.Logger
}

// Keeper supervises a live session: it waits for the session to end and, when
// the end was not intentional (idle power saving) and not permanent (auth
// rejection), re-establishes it with bounded exponential backoff. The Keeper
// owns no UI. The caller supplies Dial and observes KeeperCallbacks.
type Keeper struct {
	opts KeeperOptions
	log  *log.Logger

	mu      sync.Mutex
	cl      *Client
	stopped bool
	stopCh  chan struct{}
	wakeCh  chan struct{}
	stopOne sync.Once
}

// NewKeeper creates a Keeper. Call Attach with the initial session to start
// supervising it.
func NewKeeper(opts KeeperOptions) *Keeper {
	lg := opts.Logger

	if lg == nil {
		lg = log.New(os.Stderr, "[umbralink-keeper] ", log.LstdFlags)
	}

	return &Keeper{
		opts:   opts,
		log:    lg,
		stopCh: make(chan struct{}),
		wakeCh: make(chan struct{}, 1),
	}
}

// Attach starts supervising cl. It must be called once.
func (k *Keeper) Attach(cl *Client) {
	k.mu.Lock()
	k.cl = cl
	k.mu.Unlock()

	go k.run(cl)
}

// Session returns the current live session, or nil while reconnecting/stopped.
func (k *Keeper) Session() *Client {
	k.mu.Lock()

	defer k.mu.Unlock()

	return k.cl
}

// Stop ends supervision and closes the live session. It is the user-initiated
// stop: KeeperCallbacks.OnStopped is not invoked (the caller already knows).
func (k *Keeper) Stop() {
	var cl *Client

	k.stopOne.Do(func() {
		k.mu.Lock()
		k.stopped = true
		cl = k.cl
		k.cl = nil
		k.mu.Unlock()

		close(k.stopCh)
	})

	if cl != nil {
		cl.Close()
	}
}

// Wake makes the keeper retry immediately, cancelling the current backoff wait
// (e.g. the app returned to the foreground, so waiting is pointless).
func (k *Keeper) Wake() {
	select {
	case k.wakeCh <- struct{}{}:
	default:
	}
}

func (k *Keeper) isStopped() bool {
	k.mu.Lock()

	defer k.mu.Unlock()

	return k.stopped
}

func (k *Keeper) enabled() bool {
	if k.opts.KeepAlive == nil {
		return true
	}

	return k.opts.KeepAlive()
}

func (k *Keeper) idleTimeout() time.Duration {
	if k.opts.IdleTimeout == nil {
		return 0
	}

	return k.opts.IdleTimeout()
}

func (k *Keeper) maxRetryDelay() time.Duration {
	var d time.Duration

	if k.opts.MaxRetryDelay != nil {
		d = k.opts.MaxRetryDelay()
	}

	if d <= 0 {
		d = DefaultReconnectMaxDelay
	}

	if d < minReconnectMaxDelay {
		d = minReconnectMaxDelay
	}

	if d > maxReconnectMaxDelay {
		d = maxReconnectMaxDelay
	}

	return d
}

// run is the supervision loop.
func (k *Keeper) run(cl *Client) {
	attempt := 0

	for {
		select {
		case <-cl.Done():
		case <-k.stopCh:
			return
		}

		reason := cl.CloseError()

		k.mu.Lock()

		if k.cl == cl {
			k.cl = nil
		}

		k.mu.Unlock()

		if k.isStopped() {
			return
		}

		if !k.enabled() {
			k.stopWith(reason, false)

			return
		}

		if errors.Is(reason, ErrIdleTimeout) {
			k.stopWith(reason, true)

			return
		}

		if IsPermanentError(reason) {
			k.stopWith(reason, false)

			return
		}

		// The outage loop: retry until a session comes back, the user stops
		// us, the setting is turned off, or the link has been idle beyond the
		// configured timeout (the power-saving cutoff).
		// Start the outage clock at the disconnect: an app that was using an
		// open tunnel right up to the drop gets the full reconnect window
		// rather than inheriting a stale pre-outage LastActivity timestamp.
		idleBase := time.Now()

		for {
			if k.isStopped() {
				return
			}

			if !k.enabled() {
				k.stopWith(reason, false)

				return
			}

			if timeout := k.idleTimeout(); timeout > 0 && time.Since(idleBase) >= timeout {
				k.log.Printf("reconnect abandoned: link idle for %s", time.Since(idleBase).Round(time.Second))
				k.stopWith(ErrIdleTimeout, true)

				return
			}

			delay := backoffDelay(attempt, k.maxRetryDelay())

			if cb := k.opts.Callbacks.OnReconnecting; cb != nil {
				cb(attempt+1, delay, reason)
			}

			if !k.sleep(delay) {
				return
			}

			// The user may have disabled keep-alive (Wake cancels the sleep
			// above for exactly this check): do not dial once more.
			if !k.enabled() {
				k.stopWith(reason, false)

				return
			}

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)

			ncl, err := k.opts.Dial(ctx)

			cancel()

			if err != nil {
				if k.isStopped() {
					return
				}

				if IsPermanentError(err) {
					k.stopWith(err, false)

					return
				}

				k.log.Printf("reconnect attempt %d failed: %v", attempt+1, err)

				reason = err
				attempt++

				continue
			}

			// Re-check stopped and install the session under one lock so a
			// concurrent Stop cannot miss the session and leak it.
			k.mu.Lock()

			if k.stopped {
				k.mu.Unlock()
				ncl.Close()

				return
			}

			k.cl = ncl
			k.mu.Unlock()

			attempt = 0

			if cb := k.opts.Callbacks.OnConnected; cb != nil {
				cb(ncl)
			}

			cl = ncl

			break
		}
	}
}

// sleep waits for d, returning false when supervision must end.
func (k *Keeper) sleep(d time.Duration) bool {
	t := time.NewTimer(d)

	defer t.Stop()

	select {
	case <-t.C:
		return true
	case <-k.wakeCh:
		return true
	case <-k.stopCh:
		return false
	}
}

// stopWith records the final outcome and reports it once.
func (k *Keeper) stopWith(reason error, idle bool) {
	stopped := false

	k.stopOne.Do(func() {
		k.mu.Lock()
		k.stopped = true
		k.cl = nil
		k.mu.Unlock()

		close(k.stopCh)

		stopped = true
	})

	if stopped {
		if cb := k.opts.Callbacks.OnStopped; cb != nil {
			cb(reason, idle)
		}
	}
}
