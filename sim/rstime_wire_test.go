// SPDX-License-Identifier: Apache-2.0

package main

import (
	"slices"
	"testing"
)

func TestLiveWire(t *testing.T) {
	const id = 0x8001
	b := liveBridge{rapidBridge: rapidBridge{bridge: bridge{id: 2, ports: []port{{id: id, cost: 7}}}}}
	req, err := b.liveRequest(event{kind: start, now: 5}, 0)
	if err != nil || req.kind != 10 || req.now != 5 || len(req.data) != 109 ||
		!slices.Equal(req.data[76:], make([]byte, 33)) {
		t.Fatalf("invalid start envelope %+v: %v", req, err)
	}

	// A Root port waiting for the delay, with a retained Designated BPDU
	// and a Root transmission. Both carry TC and nonzero message age.
	wire := initialFrame
	wire[2], wire[3], wire[4], wire[27] = 2, 2, 13, 1
	be.PutUint64(wire[5:], 1)
	be.PutUint64(wire[17:], 1)
	raw := be.AppendUint64(nil, b.id)
	raw = append(raw, 1, 1)
	raw = be.AppendUint64(raw, 5)
	raw = be.AppendUint16(raw, id)
	raw = be.AppendUint16(raw, 7)
	raw = append(raw, 1)
	raw = append(raw, wire[:]...)
	raw = append(raw, 0, listening)
	raw = be.AppendUint64(raw, 5)
	raw = be.AppendUint64(raw, 3845)
	raw = append(raw, 0, 0)
	raw = be.AppendUint64(raw, 1)
	raw = be.AppendUint32(raw, 7)
	raw = be.AppendUint16(raw, id)
	raw = append(raw, rootPort, 1)
	raw = be.AppendUint16(raw, id)
	sent := wire
	sent[4], sent[27] = 9, 2
	be.PutUint32(sent[13:], 7)
	be.PutUint64(sent[17:], b.id)
	raw = append(raw, sent[:]...)
	raw = append(raw, 0)
	for _, v := range []uint64{517, 23, 1541, 2, 23} {
		raw = be.AppendUint64(raw, v)
	}
	raw = append(raw, 1)
	ready, tx, err := parseLive(b, 5, raw)
	if err != nil || len(tx) != 1 || tx[0].port != id || !slices.Equal(tx[0].data[:35], sent[:]) ||
		ready.ports[0].best != wire || ready.gates[0].due != 3845 || ready.helloAt != 517 || ready.deadline != 23 ||
		ready.clocks[0] != (livePort{expires: 1541, epoch: 2, tcUntil: 23, flush: true}) {
		t.Fatalf("round trip %+v %v: %v", ready, tx, err)
	}

	// Snapshot epoch and RX epoch are distinct. No flush bit or wakeup
	// deadline is fed back. A stale epoch must reach the Rattler core.
	next, err := ready.liveRequest(event{receive, 6, id, tx[0].data[:]}, 1)
	if err != nil || next.kind != 10 || next.now != 6 || next.ingress != id || len(next.data) != 153 ||
		!slices.Equal(next.data[:76], raw[:76]) || !slices.Equal(next.data[76:84], raw[132:140]) ||
		!slices.Equal(next.data[84:108], raw[148:172]) || next.data[108] != receive ||
		be.Uint64(next.data[109:]) != 1 || !slices.Equal(next.data[117:], tx[0].data[:]) {
		t.Fatalf("invalid receive envelope %+v: %v", next, err)
	}
	// Candidate flags are at offset 18 + 5 + 4. A heartbeat can
	// appear on the wire but never in the retained Designated vector.
	for _, flags := range []byte{0x80, 8, 0x78, 0x1e} {
		bad := slices.Clone(raw)
		bad[27] = flags
		if _, _, err := parseLive(b, 5, bad); err == nil {
			t.Fatalf("accepted candidate flags %02x", flags)
		}
	}
	for _, flags := range []byte{0x80, 24, 56} {
		bad := slices.Clone(raw)
		bad[100] = flags
		if _, _, err := parseLive(b, 5, bad); err == nil {
			t.Fatalf("accepted TX flags %02x", flags)
		}
	}
	for n := range len(raw) {
		if _, _, err := parseLive(b, 5, raw[:n]); err == nil {
			t.Fatalf("accepted length %d", n)
		}
	}
	for _, i := range []int{0, 8, 9, 17, 18, 20, 22, 23, 50, 58, 59, 75, 76, 77, 90, 92, 93, 94, 96, 123, 131, 132, 147, 148, 164, 171, 172} {
		bad := slices.Clone(raw)
		bad[i] ^= 0x80
		if _, _, err := parseLive(b, 5, bad); err == nil {
			t.Fatalf("accepted mutation at %d", i)
		}
	}
	if _, err := ready.liveRequest(event{kind: advance}, 2); err == nil {
		t.Fatal("accepted epoch on non-receive event")
	}
	ready.clocks = nil
	if _, err := ready.liveRequest(event{kind: advance}, 0); err == nil {
		t.Fatal("accepted missing clocks")
	}
}
