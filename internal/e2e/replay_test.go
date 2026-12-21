package e2e

import (
	"bytes"
	"errors"
	"testing"
)

func TestDatagramRejectsSamePairReplay(t *testing.T) {
	pair, err := NewPair(bytes.Repeat([]byte{11}, 32))
	if err != nil {
		t.Fatal(err)
	}

	sealed, err := pair.SealDatagram(testHeaderAAD, []byte("payload"))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := pair.OpenDatagram(testHeaderAAD, sealed); err != nil {
		t.Fatalf("first open: %v", err)
	}

	if _, err := pair.OpenDatagram(testHeaderAAD, sealed); !errors.Is(err, ErrReplay) {
		t.Fatalf("replayed datagram: got %v, want ErrReplay", err)
	}
}

func TestStreamRejectsReplayedSalt(t *testing.T) {
	pair, err := NewPair(bytes.Repeat([]byte{12}, 32))
	if err != nil {
		t.Fatal(err)
	}

	rw := newMemDuplex()
	sw, err := pair.OpenStream(rw, testHeaderAAD)
	if err != nil {
		t.Fatal(err)
	}

	prefix := sw.Prefix()
	raw := append([]byte(nil), rw.buf.Bytes()...)

	if _, err := pair.AcceptStream(newBytesReadWriteCloser(raw), prefix, testHeaderAAD); err != nil {
		t.Fatalf("first accept: %v", err)
	}

	if _, err := pair.AcceptStream(newBytesReadWriteCloser(raw), prefix, testHeaderAAD); !errors.Is(err, ErrReplay) {
		t.Fatalf("replayed stream salt: got %v, want ErrReplay", err)
	}
}
