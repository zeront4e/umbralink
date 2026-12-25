package protocol

import (
	"bytes"
	"encoding/base64"
	"errors"
	"testing"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	payload := []byte(`{"name":"a"}`)

	var buf bytes.Buffer

	if err := Encode(&buf, TypeAuth, payload); err != nil {
		t.Fatalf("Encode: %v", err)
	}

	env, err := Decode(&buf)

	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	if env.Type != TypeAuth {
		t.Fatalf("type = %d, want %d", env.Type, TypeAuth)
	}

	if !bytes.Equal(env.Data, payload) {
		t.Fatalf("payload = %q, want %q", env.Data, payload)
	}
}

func TestDecodeEmptyPayload(t *testing.T) {
	var buf bytes.Buffer

	if err := Encode(&buf, TypePing, nil); err != nil {
		t.Fatalf("Encode: %v", err)
	}

	env, err := Decode(&buf)

	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	if env.Type != TypePing || len(env.Data) != 0 {
		t.Fatalf("got %+v", env)
	}
}

func TestDecodeUnknownType(t *testing.T) {
	var buf bytes.Buffer

	buf.Write([]byte{255, 0, 0, 0, 0})

	_, err := Decode(&buf)

	if !errors.Is(err, ErrUnknownType) {
		t.Fatalf("err = %v, want ErrUnknownType", err)
	}
}

func TestDecodeTruncated(t *testing.T) {
	var buf bytes.Buffer

	buf.Write([]byte{byte(TypeHello), 0, 0, 0, 10, 1, 2})

	if _, err := Decode(&buf); err == nil {
		t.Fatal("expected error for truncated payload")
	}
}

func TestAuthSignPayload(t *testing.T) {
	nonce := bytes.Repeat([]byte("n"), 16)
	binding := bytes.Repeat([]byte("b"), 32)

	a := Auth{ClientName: "a", CreatedAt: 1234567890}

	want := []byte("umbralink/auth/v3\x00")
	want = append(want, 0x00, 0x01) // length of "a"
	want = append(want, 'a')
	want = append(want, 0x00, 0x0a) // length of "1234567890"
	want = append(want, []byte("1234567890")...)
	want = append(want, 0x00, 32) // length of the TLS channel binding
	want = append(want, binding...)
	want = append(want, nonce...)

	got := a.SignPayload(nonce, binding)

	if !bytes.Equal(got, want) {
		t.Fatalf("SignPayload = %q, want %q", got, want)
	}
}

func TestTopologyJSONRoundTrip(t *testing.T) {
	top := Topology{Peers: []Peer{{
		ID:       "z",
		LocalIP:  "127.0.0.4",
		IsServer: true,
		Online:   true,
		Services: []Service{{
			Name: "http",
			Ports: []ServicePort{
				{Port: 80, Protocol: "tcp"},
				{Port: 8475, Protocol: "udp"},
			},
		}},
	}}}

	data, err := EncodeJSON(&top)

	if err != nil {
		t.Fatalf("EncodeJSON: %v", err)
	}

	var back Topology

	if err := DecodeJSON(data, &back); err != nil {
		t.Fatalf("DecodeJSON: %v", err)
	}

	if len(back.Peers) != 1 || back.Peers[0].Services[0].Ports[1].Protocol != "udp" {
		t.Fatalf("round trip failed: %+v", back)
	}
}

func TestDataHeaderRoundTrip(t *testing.T) {
	var buf bytes.Buffer

	if err := EncodeDataHeader(&buf, ProtoUDP, 8475, "client-b", "client-a"); err != nil {
		t.Fatalf("EncodeDataHeader: %v", err)
	}

	hdr, err := DecodeDataHeader(&buf)

	if err != nil {
		t.Fatalf("DecodeDataHeader: %v", err)
	}

	if hdr.Proto != ProtoUDP || hdr.Port != 8475 || hdr.Target != "client-b" || hdr.Source != "client-a" {
		t.Fatalf("got %+v", hdr)
	}

	// empty source
	buf.Reset()

	if err := EncodeDataHeader(&buf, ProtoTCP, 80, "z", ""); err != nil {
		t.Fatalf("EncodeDataHeader: %v", err)
	}

	hdr, err = DecodeDataHeader(&buf)

	if err != nil {
		t.Fatalf("DecodeDataHeader: %v", err)
	}

	if hdr.Target != "z" || hdr.Source != "" || hdr.Proto != ProtoTCP {
		t.Fatalf("got %+v", hdr)
	}
}

func TestDataHeaderErrors(t *testing.T) {
	var buf bytes.Buffer

	if err := EncodeDataHeader(&buf, ProtoTCP, 0, "x", ""); err == nil {
		t.Fatal("expected error for port 0")
	}

	if err := EncodeDataHeader(&buf, ProtoTCP, 80, "", ""); err == nil {
		t.Fatal("expected error for empty target")
	}

	buf.Reset()
	buf.Write([]byte{200, 0, 0, 0})

	if _, err := DecodeDataHeader(&buf); err == nil {
		t.Fatal("expected error for unknown proto")
	}
}

func TestDataHeaderDecodeRejectsPortZero(t *testing.T) {
	// A header with port 0 is rejected on decode, like on encode: port 0
	// names no service, so a conforming sender never produces it.
	var buf bytes.Buffer

	buf.Write([]byte{ProtoTCP, 0, 0, 1, 'x', 0})

	if _, err := DecodeDataHeader(&buf); err == nil {
		t.Fatal("DecodeDataHeader accepted port 0")
	}
}

func TestProtoPairRoundTrip(t *testing.T) {
	// A pairing header carries no service port (port 0) and is stream-only.
	var buf bytes.Buffer

	if err := EncodeDataHeader(&buf, ProtoPair, 0, "client-b", "client-a"); err != nil {
		t.Fatalf("EncodeDataHeader(ProtoPair): %v", err)
	}

	hdr, err := DecodeDataHeader(&buf)

	if err != nil {
		t.Fatalf("DecodeDataHeader(ProtoPair): %v", err)
	}

	if hdr.Proto != ProtoPair || hdr.Port != 0 || hdr.Target != "client-b" || hdr.Source != "client-a" {
		t.Fatalf("got %+v", hdr)
	}

	if !IsKnownProto(ProtoPair) || !IsKnownProto(ProtoTCP) || !IsKnownProto(ProtoUDP) {
		t.Fatal("IsKnownProto rejected a known proto")
	}

	if IsKnownProto(200) {
		t.Fatal("IsKnownProto accepted an unknown proto")
	}
}

func TestDataHeaderAADDeterministic(t *testing.T) {
	a := DataHeader{Proto: ProtoUDP, Port: 9002, Target: "client-b", Source: "client-a"}
	b := DataHeader{Proto: ProtoUDP, Port: 9002, Target: "client-b", Source: "client-a"}

	if !bytes.Equal(a.AAD(), b.AAD()) {
		t.Fatal("AAD is not deterministic")
	}

	// Any routing field change must change the AAD (it is authenticated by
	// the datagram layer).
	for _, c := range []DataHeader{
		{Proto: ProtoTCP, Port: 9002, Target: "client-b", Source: "client-a"},
		{Proto: ProtoUDP, Port: 9003, Target: "client-b", Source: "client-a"},
		{Proto: ProtoUDP, Port: 9002, Target: "client-c", Source: "client-a"},
		{Proto: ProtoUDP, Port: 9002, Target: "client-b", Source: "client-c"},
	} {
		if bytes.Equal(c.AAD(), a.AAD()) {
			t.Fatalf("AAD collision for %+v", c)
		}
	}
}

func TestDataHeaderReencodeStable(t *testing.T) {
	// The E2E stream layer binds DataHeader.AAD() (the canonical encoding) on
	// both ends, and the server re-encodes a relayed header from its decoded
	// fields. Re-encoding a decoded header MUST reproduce the exact bytes, or
	// the AAD would differ and every client-to-client stream would fail.
	hdr := DataHeader{Proto: ProtoTCP, Port: 9001, Target: "client-b", Source: "client-a"}

	var buf bytes.Buffer

	if err := EncodeDataHeader(&buf, hdr.Proto, hdr.Port, hdr.Target, hdr.Source); err != nil {
		t.Fatal(err)
	}

	wire := buf.Bytes()

	dec, err := DecodeDataHeader(bytes.NewReader(wire))

	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(dec.AAD(), hdr.AAD()) {
		t.Fatal("AAD of a decoded header differs from the original")
	}

	buf.Reset()

	if err := EncodeDataHeader(&buf, dec.Proto, dec.Port, dec.Target, dec.Source); err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(buf.Bytes(), wire) {
		t.Fatal("re-encoding a decoded header changed the wire bytes")
	}
}

func TestAuthJSONRoundTrip(t *testing.T) {
	a := Auth{
		ClientName: "a",
		PublicKey:  base64.StdEncoding.EncodeToString(make([]byte, 32)),
		CreatedAt:  1700000000,
		Signature:  base64.StdEncoding.EncodeToString(make([]byte, 64)),
	}

	data, err := EncodeJSON(&a)

	if err != nil {
		t.Fatalf("EncodeJSON: %v", err)
	}

	var back Auth

	if err := DecodeJSON(data, &back); err != nil {
		t.Fatalf("DecodeJSON: %v", err)
	}

	if back != a {
		t.Fatalf("round trip mismatch: %+v vs %+v", back, a)
	}
}
