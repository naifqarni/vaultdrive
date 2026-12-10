package server

import (
	"bytes"
	"testing"
)

// splitPackets handles every OpenPGP length form, partial lengths (which
// openpgp.js uses for streamed data) included, and refuses truncation.
func TestSplitPackets(t *testing.T) {
	data := bytes.Repeat([]byte{7}, 600)
	var b []byte
	b = append(b, 0xc0|18, 224+9)       // new format SEIPD, partial: 512 bytes
	b = append(b, data[:512]...)        //
	b = append(b, 88)                   // last chunk: 88 bytes
	b = append(b, data[512:]...)        //
	b = append(b, 0xc0|1, 192, 8)       // two-byte length: 200 bytes
	b = append(b, make([]byte, 200)...) //
	b = append(b, 0x80|2<<2|0, 3, 1, 2, 3)
	pkts, err := splitPackets(b)
	if err != nil || len(pkts) != 3 || pkts[0].tag != 18 || len(pkts[0].raw) != 2+512+1+88 ||
		pkts[1].tag != 1 || len(pkts[1].raw) != 203 || pkts[2].tag != 2 || len(pkts[2].raw) != 5 {
		t.Fatalf("split: %v %+v", err, pkts)
	}
	for _, bad := range [][]byte{nil, {0x01}, {0xc0 | 18, 10, 1}, {0xc0 | 18, 224 + 9, 1}, {0xc0 | 18, 255, 0, 0}} {
		if _, err := splitPackets(bad); err == nil {
			t.Errorf("accepted %x", bad)
		}
	}
}
