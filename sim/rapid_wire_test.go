// SPDX-License-Identifier: Apache-2.0

package main

import (
	"slices"
	"testing"
)

func TestRapidWire(t *testing.T) {
	b := rapidBridge{bridge: examples()[0].g.initial[0]}
	req, err := b.request(event{kind: start, now: 5})
	if err != nil || req.kind != 9 || req.now != 5 || len(req.data) != 77 || req.data[76] != start {
		t.Fatalf("invalid start envelope %+v: %v", req, err)
	}
	// One waiting designated port, followed by a proposal on that port.
	raw := be.AppendUint64(nil, b.id)
	raw = append(raw, 1, 1)
	raw = be.AppendUint64(raw, 5)
	raw = be.AppendUint16(raw, 0x8001)
	raw = be.AppendUint16(raw, 7)
	raw = append(raw, make([]byte, 37)...)
	raw = append(raw, listening)
	raw = be.AppendUint64(raw, 5)
	raw = be.AppendUint64(raw, 3845)
	raw = append(raw, 0, 0)
	raw = be.AppendUint64(raw, b.id)
	raw = append(raw, 0, 0, 0, 0, 0, 0, designated, 1, 0x80, 1)
	wire := initialFrame
	wire[2], wire[3], wire[4] = 2, 2, 14
	raw = append(raw, wire[:]...)
	raw = append(raw, 0)
	ready, tx, err := parseRapid(b, 5, raw)
	if err != nil || len(tx) != 1 || !slices.Equal(tx[0].data[:35], wire[:]) || ready.gates[0].due != 3845 {
		t.Fatalf("round trip %+v %v: %v", ready, tx, err)
	}
	next, err := ready.request(event{kind: advance, now: 3845})
	if err != nil || !slices.Equal(next.data[:76], raw[:76]) || next.data[76] != advance {
		t.Fatalf("unexpected saved snapshot %v: %v", next, err)
	}
	for n := range len(raw) {
		if _, _, err := parseRapid(b, 5, raw[:n]); err == nil {
			t.Fatalf("accepted length %d", n)
		}
	}
	for _, i := range []int{0, 8, 9, 17, 18, 20, 22, 23, 58, 59, 75, 76, 77, 92, 93, 98, len(raw) - 1} {
		bad := slices.Clone(raw)
		bad[i] ^= 0x80
		if _, _, err := parseRapid(b, 5, bad); err == nil {
			t.Fatalf("accepted mutation at %d", i)
		}
	}
	ready.gates = nil
	if _, err := ready.request(event{kind: advance}); err == nil {
		t.Fatal("missing gates accepted")
	}
}
