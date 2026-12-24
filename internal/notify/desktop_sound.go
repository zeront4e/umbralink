//go:build (linux && !android) || windows

package notify

import (
	"bytes"
	"errors"
	"sync"
	"time"

	"github.com/ebitengine/oto/v3"
)

// The desktop sound player is pure Go (oto uses PulseAudio/ALSA on Linux and
// WASAPI/DirectSound/WinMM on Windows, without CGO). There can only be one
// oto context per process, so it is initialized lazily once.
var (
	audioMu        sync.Mutex
	audioAttempted bool
	audioCtx       *oto.Context
	audioErr       error
	audioPlayer    *oto.Player
)

// ensureAudioContextLocked initializes the one process-wide oto context once.
// The caller must hold audioMu.
func ensureAudioContextLocked() error {
	if !audioAttempted {
		audioAttempted = true

		ctx, ready, err := oto.NewContext(&oto.NewContextOptions{
			SampleRate:      audioSampleRate,
			ChannelCount:    2,
			Format:          oto.FormatSignedInt16LE,
			ApplicationName: "umbralink",
		})

		if err != nil {
			audioErr = err
		} else {
			<-ready

			if err := ctx.Err(); err != nil {
				audioErr = err
			} else {
				audioCtx = ctx
			}
		}
	}

	if audioCtx == nil {
		if audioErr == nil {
			audioErr = errors.New("audio output unavailable")
		}

		return audioErr
	}

	return nil
}

// audioReady initializes the audio backend without starting playback, so
// callers can decide between a silent toast and the platform default sound
// before displaying the notification.
func audioReady() error {
	audioMu.Lock()
	defer audioMu.Unlock()

	return ensureAudioContextLocked()
}

func playPCM(pcm []byte) error {
	if len(pcm) == 0 {
		return errors.New("no audio data")
	}

	audioMu.Lock()
	defer audioMu.Unlock()

	if err := ensureAudioContextLocked(); err != nil {
		return err
	}

	if audioPlayer != nil {
		audioPlayer.PauseAndStopReading()
		audioPlayer = nil
	}

	player := audioCtx.NewPlayer(bytes.NewReader(pcm))
	player.Play()

	audioPlayer = player

	go func() {
		for player.IsPlaying() {
			time.Sleep(50 * time.Millisecond)
		}

		audioMu.Lock()

		if audioPlayer == player {
			audioPlayer = nil
		}

		audioMu.Unlock()
	}()

	return nil
}
