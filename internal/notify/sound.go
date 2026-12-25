package notify

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/hajimehoshi/go-mp3"
	"github.com/jfreymuth/oggvorbis"
)

// Sound validation limits.
const (
	// MaxSoundBytes bounds the raw encoded sound payload.
	MaxSoundBytes = 2 << 20
	// MaxSoundDuration bounds the decoded duration.
	MaxSoundDuration = 15 * time.Second
	// audioSampleRate is the output sample rate used by the desktop player.
	audioSampleRate = 44100
)

const (
	soundWAV = "wav"
	soundOGG = "ogg"
	soundMP3 = "mp3"
)

// ValidateSound validates a WAV, OGG Vorbis or MP3 payload with the same
// limits used for notification playback and returns the canonical extension
// ("wav", "ogg" or "mp3"). It does not keep the payload.
func ValidateSound(data []byte) (string, error) {
	kind, _, err := decodeSound(data)
	return kind, err
}

// decodeSound validates an encoded WAV, OGG Vorbis or MP3 payload and
// decodes it to stereo signed 16-bit little-endian PCM at audioSampleRate.
// It returns the canonical file extension for the detected format.
func decodeSound(data []byte) (kind string, pcm []byte, err error) {
	if len(data) == 0 {
		return "", nil, errors.New("sound is empty")
	}

	if len(data) > MaxSoundBytes {
		return "", nil, fmt.Errorf("sound too large (%d > %d bytes)", len(data), MaxSoundBytes)
	}

	switch {
	case len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WAVE":
		pcm, err = decodeWAV(data)
		return soundWAV, pcm, err
	case len(data) >= 4 && string(data[0:4]) == "OggS":
		pcm, err = decodeOGG(data)
		return soundOGG, pcm, err
	case looksLikeMP3(data):
		pcm, err = decodeMP3(data)
		return soundMP3, pcm, err
	default:
		return "", nil, errors.New("unsupported sound format (use WAV, OGG Vorbis or MP3)")
	}
}

func looksLikeMP3(data []byte) bool {
	if len(data) >= 3 && string(data[0:3]) == "ID3" {
		return true
	}

	// MPEG audio frame sync: 11 set bits.
	return len(data) >= 2 && data[0] == 0xff && data[1]&0xe0 == 0xe0
}

func maxFramesAt(rate int) int {
	return int(MaxSoundDuration/time.Second) * rate
}

func appendStereo(dst []int16, left, right int16) []int16 {
	return append(dst, left, right)
}

func clamp16(v int32) int16 {
	if v > math.MaxInt16 {
		return math.MaxInt16
	}

	if v < math.MinInt16 {
		return math.MinInt16
	}

	return int16(v)
}

func decodeWAV(data []byte) ([]byte, error) {
	if len(data) < 12 {
		return nil, errors.New("invalid WAV: file too short")
	}

	var (
		haveFmt      bool
		audioFormat  uint16
		channels     int
		sampleRate   int
		bitsPerSampl int
		blockAlign   int
		dataChunk    []byte
	)

	for off := 12; off+8 <= len(data); {
		id := string(data[off : off+4])
		rawSize := binary.LittleEndian.Uint32(data[off+4 : off+8])
		off += 8

		// Do the bounds arithmetic in uint64 and compare against the
		// remaining length before converting to int: on 32-bit platforms
		// int(rawSize) can be negative and off+size would wrap.
		if uint64(rawSize) > uint64(len(data)-off) {
			return nil, errors.New("invalid WAV: truncated chunk")
		}

		size := int(rawSize)
		chunk := data[off : off+size]

		switch id {
		case "fmt ":
			if len(chunk) < 16 {
				return nil, errors.New("invalid WAV: short fmt chunk")
			}

			audioFormat = binary.LittleEndian.Uint16(chunk[0:2])
			channels = int(binary.LittleEndian.Uint16(chunk[2:4]))
			sampleRate = int(binary.LittleEndian.Uint32(chunk[4:8]))
			blockAlign = int(binary.LittleEndian.Uint16(chunk[12:14]))
			bitsPerSampl = int(binary.LittleEndian.Uint16(chunk[14:16]))
			haveFmt = true
		case "data":
			dataChunk = chunk
		}

		off += size

		if size%2 == 1 {
			off++ // chunks are word-aligned
		}
	}

	if !haveFmt {
		return nil, errors.New("invalid WAV: missing fmt chunk")
	}

	if audioFormat != 1 && audioFormat != 3 {
		return nil, fmt.Errorf("unsupported WAV encoding (format %d. Use PCM or float)", audioFormat)
	}

	if audioFormat == 3 && bitsPerSampl != 32 {
		return nil, fmt.Errorf("unsupported WAV float depth %d (use 32-bit float)", bitsPerSampl)
	}

	if channels != 1 && channels != 2 {
		return nil, fmt.Errorf("unsupported WAV channel count %d (use mono or stereo)", channels)
	}

	if sampleRate <= 0 || sampleRate > 384000 {
		return nil, fmt.Errorf("invalid WAV sample rate %d", sampleRate)
	}

	if bitsPerSampl != 8 && bitsPerSampl != 16 && bitsPerSampl != 24 && bitsPerSampl != 32 {
		return nil, fmt.Errorf("unsupported WAV bit depth %d", bitsPerSampl)
	}

	if blockAlign <= 0 {
		blockAlign = channels * bitsPerSampl / 8
	}

	bytesPerSample := bitsPerSampl / 8

	if blockAlign < channels*bytesPerSample || len(dataChunk) < blockAlign {
		return nil, errors.New("invalid WAV: bad block alignment or empty data")
	}

	frames := len(dataChunk) / blockAlign

	if frames == 0 {
		return nil, errors.New("invalid WAV: no audio frames")
	}

	if frames > maxFramesAt(sampleRate) {
		return nil, fmt.Errorf("sound too long (max %s)", MaxSoundDuration)
	}

	stereo := make([]int16, 0, frames*2)

	for f := 0; f < frames; f++ {
		frame := dataChunk[f*blockAlign : f*blockAlign+blockAlign]

		var samples [2]int16

		for ch := 0; ch < channels; ch++ {
			s := frame[ch*bytesPerSample:]

			var v int16

			switch {
			case audioFormat == 3 && bitsPerSampl == 32:
				fv := math.Float32frombits(binary.LittleEndian.Uint32(s[:4]))

				if math.IsNaN(float64(fv)) || math.IsInf(float64(fv), 0) {
					fv = 0
				}

				if fv > 1 {
					fv = 1
				} else if fv < -1 {
					fv = -1
				}

				v = int16(math.Round(float64(fv) * 32767))
			case bitsPerSampl == 8:
				v = int16(int(s[0])-128) << 8
			case bitsPerSampl == 16:
				v = int16(binary.LittleEndian.Uint16(s[:2]))
			case bitsPerSampl == 24:
				raw := int32(s[0]) | int32(s[1])<<8 | int32(s[2])<<16

				if raw&0x800000 != 0 {
					raw |= ^0xffffff
				}

				v = int16(raw >> 8)
			case bitsPerSampl == 32:
				v = int16(int32(binary.LittleEndian.Uint32(s[:4])) >> 16)
			default:
				return nil, errors.New("unsupported WAV sample format")
			}

			samples[ch] = v
		}

		if channels == 1 {
			stereo = appendStereo(stereo, samples[0], samples[0])
		} else {
			stereo = appendStereo(stereo, samples[0], samples[1])
		}
	}

	return encodeStereo(stereo, sampleRate), nil
}

func decodeOGG(data []byte) ([]byte, error) {
	r, err := oggvorbis.NewReader(bytes.NewReader(data))

	if err != nil {
		return nil, fmt.Errorf("invalid OGG Vorbis: %w", err)
	}

	rate := r.SampleRate()
	channels := r.Channels()

	if rate <= 0 || rate > 384000 {
		return nil, fmt.Errorf("invalid OGG Vorbis sample rate %d", rate)
	}

	if channels != 1 && channels != 2 {
		return nil, fmt.Errorf("unsupported OGG Vorbis channel count %d (use mono or stereo)", channels)
	}

	maxFrames := maxFramesAt(rate)
	frameCount := 0
	stereo := make([]int16, 0, 8192)

	buf := make([]float32, 4096*channels)

	for {
		n, readErr := r.Read(buf)

		if n > 0 {
			if n%channels != 0 {
				n -= n % channels
			}

			samples := n / channels

			if frameCount+samples > maxFrames {
				return nil, fmt.Errorf("sound too long (max %s)", MaxSoundDuration)
			}

			for i := 0; i < samples; i++ {
				toInt16 := func(v float32) int16 {
					if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
						return 0
					}

					if v > 1 {
						v = 1
					} else if v < -1 {
						v = -1
					}

					return int16(math.Round(float64(v) * 32767))
				}

				if channels == 1 {
					v := toInt16(buf[i])
					stereo = appendStereo(stereo, v, v)
				} else {
					stereo = appendStereo(stereo, toInt16(buf[i*2]), toInt16(buf[i*2+1]))
				}
			}

			frameCount += samples
		}

		if errors.Is(readErr, io.EOF) {
			break
		}

		if readErr != nil {
			return nil, fmt.Errorf("decode OGG Vorbis: %w", readErr)
		}
	}

	if len(stereo) == 0 {
		return nil, errors.New("invalid OGG Vorbis: no audio frames")
	}

	return encodeStereo(stereo, rate), nil
}

func decodeMP3(data []byte) ([]byte, error) {
	d, err := mp3.NewDecoder(bytes.NewReader(data))

	if err != nil {
		return nil, fmt.Errorf("invalid MP3: %w", err)
	}

	rate := d.SampleRate()

	if rate <= 0 || rate > 384000 {
		return nil, fmt.Errorf("invalid MP3 sample rate %d", rate)
	}

	maxFrames := maxFramesAt(rate)
	maxBytes := maxFrames * 4 // stereo, 16-bit little-endian

	var raw []byte

	buf := make([]byte, 16<<10)

	for {
		n, readErr := d.Read(buf)

		if n > 0 {
			if len(raw)+n > maxBytes {
				return nil, fmt.Errorf("sound too long (max %s)", MaxSoundDuration)
			}

			raw = append(raw, buf[:n]...)
		}

		if errors.Is(readErr, io.EOF) {
			break
		}

		if readErr != nil {
			return nil, fmt.Errorf("decode MP3: %w", readErr)
		}
	}

	if len(raw) < 4 {
		return nil, errors.New("invalid MP3: no audio frames")
	}

	raw = raw[:len(raw)-(len(raw)%4)]

	frames := len(raw) / 4
	stereo := make([]int16, 0, frames*2)

	for i := 0; i < len(raw); i += 2 {
		stereo = append(stereo, int16(binary.LittleEndian.Uint16(raw[i:i+2])))
	}

	return encodeStereo(stereo, rate), nil
}

// encodeStereo resamples interleaved stereo int16 samples at srcRate to
// audioSampleRate and returns little-endian PCM bytes.
func encodeStereo(src []int16, srcRate int) []byte {
	srcFrames := len(src) / 2

	if srcFrames == 0 {
		return nil
	}

	if srcRate == audioSampleRate {
		out := make([]byte, len(src)*2)

		for i, v := range src {
			binary.LittleEndian.PutUint16(out[i*2:], uint16(v))
		}

		return out
	}

	dstFrames := int(math.Round(float64(srcFrames) * float64(audioSampleRate) / float64(srcRate)))

	if dstFrames < 1 {
		dstFrames = 1
	}

	out := make([]byte, dstFrames*4)

	for i := 0; i < dstFrames; i++ {
		pos := float64(i) * float64(srcRate) / float64(audioSampleRate)

		idx := int(pos)

		if idx >= srcFrames-1 {
			idx = srcFrames - 2

			if idx < 0 {
				idx = 0
			}
		}

		frac := pos - float64(idx)

		if frac < 0 {
			frac = 0
		} else if frac > 1 {
			frac = 1
		}

		next := idx + 1

		if next >= srcFrames {
			next = srcFrames - 1
		}

		interp := func(a, b int16) int16 {
			return clamp16(int32(math.Round(float64(a) + (float64(b)-float64(a))*frac)))
		}

		left := interp(src[idx*2], src[next*2])
		right := interp(src[idx*2+1], src[next*2+1])

		binary.LittleEndian.PutUint16(out[i*4:], uint16(left))
		binary.LittleEndian.PutUint16(out[i*4+2:], uint16(right))
	}

	return out
}
