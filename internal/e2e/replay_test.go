package e2e

import (
	"errors"
	"testing"
)

func TestDatagramRejectsSamePairReplay(t *testing.T) {
	sender, receiver := newTestPairs(t, 11)

	sealed, err := sender.SealDatagram(testHeaderAAD, []byte("payload"))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := receiver.OpenDatagram(testHeaderAAD, sealed); err != nil {
		t.Fatalf("first open: %v", err)
	}

	if _, err := receiver.OpenDatagram(testHeaderAAD, sealed); !errors.Is(err, ErrReplay) {
		t.Fatalf("replayed datagram: got %v, want ErrReplay", err)
	}
}

func TestDatagramRejectsReplayAfterWindowAdvance(t *testing.T) {
	sender, receiver := newTestPairs(t, 12)

	first, err := sender.SealDatagram(testHeaderAAD, []byte("first"))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := receiver.OpenDatagram(testHeaderAAD, first); err != nil {
		t.Fatalf("first open: %v", err)
	}

	// Advance the receive window well past its capacity. A bounded evicting
	// cache used to forget the first nonce here and accept its replay.
	for i := 0; i < replayWindowSize+256; i++ {
		sealed, err := sender.SealDatagram(testHeaderAAD, []byte("later"))
		if err != nil {
			t.Fatal(err)
		}

		if _, err := receiver.OpenDatagram(testHeaderAAD, sealed); err != nil {
			t.Fatalf("open later %d: %v", i, err)
		}
	}

	if _, err := receiver.OpenDatagram(testHeaderAAD, first); !errors.Is(err, ErrReplay) {
		t.Fatalf("stale replayed datagram after window advance: got %v, want ErrReplay", err)
	}
}

func TestStreamRejectsReplayedPrefix(t *testing.T) {
	sender, receiver := newTestPairs(t, 13)

	rw := newMemDuplex()
	sw, err := sender.OpenStream(rw, testHeaderAAD)
	if err != nil {
		t.Fatal(err)
	}

	prefix := sw.Prefix()
	raw := append([]byte(nil), rw.buf.Bytes()...)

	if _, err := receiver.AcceptStream(newBytesReadWriteCloser(raw), prefix, testHeaderAAD); err != nil {
		t.Fatalf("first accept: %v", err)
	}

	if _, err := receiver.AcceptStream(newBytesReadWriteCloser(raw), prefix, testHeaderAAD); !errors.Is(err, ErrReplay) {
		t.Fatalf("replayed stream prefix: got %v, want ErrReplay", err)
	}
}

func TestStreamRejectsReplayAfterWindowAdvance(t *testing.T) {
	sender, receiver := newTestPairs(t, 14)

	// Capture one early stream prefix (its records are not needed to exercise
	// the sequence check).
	first := newMemDuplex()
	sw, err := sender.OpenStream(first, testHeaderAAD)
	if err != nil {
		t.Fatal(err)
	}

	firstPrefix := sw.Prefix()
	firstRaw := append([]byte(nil), first.buf.Bytes()...)

	if _, err := receiver.AcceptStream(newBytesReadWriteCloser(firstRaw), firstPrefix, testHeaderAAD); err != nil {
		t.Fatalf("first accept: %v", err)
	}

	// Open enough later streams to move the sequence window far beyond the
	// first sequence number. An evicting salt cache used to accept the replay.
	for i := 0; i < replayWindowSize+256; i++ {
		rw := newMemDuplex()
		s, err := sender.OpenStream(rw, testHeaderAAD)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := receiver.AcceptStream(newBytesReadWriteCloser(rw.buf.Bytes()), s.Prefix(), testHeaderAAD); err != nil {
			t.Fatalf("accept later %d: %v", i, err)
		}
	}

	if _, err := receiver.AcceptStream(newBytesReadWriteCloser(firstRaw), firstPrefix, testHeaderAAD); !errors.Is(err, ErrReplay) {
		t.Fatalf("stale replayed stream after window advance: got %v, want ErrReplay", err)
	}
}

// Ensure the replay window shift keeps older in-window bits: a stream opened
// out of order within the window is accepted once, then rejected.
func TestReplayWindowOutOfOrder(t *testing.T) {
	sender, receiver := newTestPairs(t, 15)

	rw0 := newMemDuplex()
	sw0, err := sender.OpenStream(rw0, testHeaderAAD)
	if err != nil {
		t.Fatal(err)
	}

	rw1 := newMemDuplex()
	sw1, err := sender.OpenStream(rw1, testHeaderAAD)
	if err != nil {
		t.Fatal(err)
	}

	// Accept sequence 1 first, then sequence 0 (still inside the window).
	if _, err := receiver.AcceptStream(newBytesReadWriteCloser(rw1.buf.Bytes()), sw1.Prefix(), testHeaderAAD); err != nil {
		t.Fatalf("accept seq 1: %v", err)
	}

	if _, err := receiver.AcceptStream(newBytesReadWriteCloser(rw0.buf.Bytes()), sw0.Prefix(), testHeaderAAD); err != nil {
		t.Fatalf("accept seq 0 out of order: %v", err)
	}

	if _, err := receiver.AcceptStream(newBytesReadWriteCloser(rw0.buf.Bytes()), sw0.Prefix(), testHeaderAAD); !errors.Is(err, ErrReplay) {
		t.Fatalf("replayed seq 0: got %v, want ErrReplay", err)
	}
}
