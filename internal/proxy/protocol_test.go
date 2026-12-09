package proxy

import (
	"bytes"
	"testing"
)

func TestVarIntRoundTripNegative(t *testing.T) {
	for _, v := range []VarInt{0, 1, 127, 128, 25565, -1, -2147483648} {
		var buf bytes.Buffer
		if err := WriteVarInt(&buf, v); err != nil {
			t.Fatal(err)
		}
		if buf.Len() != v.Len() {
			t.Errorf("Len(%d) = %d, encoded %d bytes", v, v.Len(), buf.Len())
		}
		got, err := ReadVarInt(&buf)
		if err != nil || got != v {
			t.Errorf("round trip %d -> %d (%v)", v, got, err)
		}
	}
}

func TestHandshakeRejectsBadAddressLength(t *testing.T) {
	// packet: id 0x00, protocol 1, address length -1 (5-byte varint)
	body := []byte{0x00, 0x01, 0xff, 0xff, 0xff, 0xff, 0x0f}
	pkt := append([]byte{byte(len(body))}, body...)
	if _, err := ReadHandshakePacket(bytes.NewReader(pkt)); err == nil {
		t.Fatal("expected error for negative address length")
	}
}
