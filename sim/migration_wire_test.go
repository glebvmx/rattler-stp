// SPDX-License-Identifier: Apache-2.0

package main

import (
	"slices"
	"testing"
)

func TestMixedWire(t *testing.T) {
	cfg := bridge{id: 1, ports: []port{{id: 0x8001, cost: 7}, {id: 0x8002, cost: 7}, {id: 0x8003, cost: 7}}}
	b := mixedBridge{liveBridge: liveBridge{rapidBridge: rapidBridge{bridge: cfg}}}
	b.modes = []portMode{{}, {edge: true}, {edge: true, guard: true}}
	req, err := b.mixedRequest(event{kind: start, now: 5}, 0)
	if err != nil || req.kind != 11 || req.now != 5 || len(req.data) != 300 ||
		req.data[272] != 0 || req.data[281] != 2 || req.data[290] != 6 || req.data[299] != start {
		t.Fatalf("invalid migration start envelope %+v: %v", req, err)
	}

	// A classic port with a normalized retained vector, a forwarding edge
	// port and a port disabled by guard. The migration timer expires first.
	best := initialFrame
	best[2], best[3], best[4] = 2, 2, 12
	be.PutUint64(best[5:], 2)
	be.PutUint64(best[17:], 2)
	raw := be.AppendUint64(nil, cfg.id)
	raw = append(raw, 3, 1)
	raw = be.AppendUint64(raw, 5)
	for i, p := range cfg.ports {
		raw = be.AppendUint16(raw, p.id)
		raw = be.AppendUint16(raw, p.cost)
		if i == 0 {
			raw = append(raw, 1)
			raw = append(raw, best[:]...)
			raw = append(raw, 0, listening)
			raw = be.AppendUint64(raw, 5)
			raw = be.AppendUint64(raw, 3845)
			raw = append(raw, 0, 0)
		} else {
			raw = append(raw, make([]byte, 56)...)
			if i == 1 {
				raw[len(raw)-19] = forwarding
				raw[len(raw)-2], raw[len(raw)-1] = 1, 1
			}
		}
	}
	raw = be.AppendUint64(raw, cfg.id)
	raw = append(raw, 0, 0, 0, 0, 0, 0, designated, designated, blocked, 2)
	classic := initialFrame
	be.PutUint64(classic[5:], cfg.id)
	be.PutUint64(classic[17:], cfg.id)
	rapid := classic
	rapid[2], rapid[3], rapid[4], rapid[26] = 2, 2, 60, 2
	for _, frame := range []bpdu{classic, rapid} {
		raw = append(raw, frame[25:27]...)
		raw = append(raw, frame[:]...)
		raw = append(raw, 0)
	}
	raw = be.AppendUint64(raw, 517)
	raw = be.AppendUint64(raw, 23)
	for i, expires := range []uint64{1541, 1541, 0} {
		raw = be.AppendUint64(raw, expires)
		raw = be.AppendUint64(raw, uint64(i+2))
		raw = be.AppendUint64(raw, 0)
		raw = append(raw, 0)
	}
	for i, flags := range []byte{1, 2, 14} {
		raw = append(raw, flags)
		raw = be.AppendUint64(raw, []uint64{23, 0, 0}[i])
	}
	ready, tx, err := parseMixed(b, 5, raw)
	want := []portMode{{classic: true, until: 23}, {edge: true}, {edge: true, guard: true, tripped: true}}
	if err != nil || len(tx) != 2 || tx[0].port != 0x8001 || tx[1].port != 0x8002 ||
		!slices.Equal(tx[0].data, classic[:]) || !slices.Equal(tx[1].data, append(rapid[:], 0)) ||
		!slices.Equal(ready.modes, want) || ready.deadline != 23 || ready.ports[0].best != best {
		t.Fatalf("mixed round trip %+v %v: %v", ready, tx, err)
	}
	for _, a := range tx {
		rx, err := ready.mixedRequest(event{receive, 6, a.port, a.data}, 123)
		if err != nil || rx.kind != 11 || rx.ingress != a.port || len(rx.data) != 308+len(a.data) ||
			!slices.Equal(rx.data[272:299], raw[383:]) || rx.data[299] != receive ||
			be.Uint64(rx.data[300:]) != 123 || !slices.Equal(rx.data[308:], a.data) {
			t.Fatalf("invalid migration RX %+v: %v", rx, err)
		}
	}
	for _, kind := range []byte{mcheck, resetGuard} {
		cmd, err := ready.mixedRequest(event{kind: kind, now: 6, ingress: 0x8003}, 0)
		if err != nil || len(cmd.data) != 300 || cmd.data[299] != kind || cmd.ingress != 0x8003 {
			t.Fatalf("invalid port command %+v: %v", cmd, err)
		}
		if _, err := ready.mixedRequest(event{kind: kind}, 0); err == nil {
			t.Fatal("accepted command without a port")
		}
		if _, err := ready.mixedRequest(event{kind, 6, 0x8003, []byte{0}}, 0); err == nil {
			t.Fatal("accepted command payload")
		}
	}
	for n := range len(raw) {
		if _, _, err := parseMixed(b, 5, raw[:n]); err == nil {
			t.Fatalf("accepted length %d", n)
		}
	}
	for _, i := range []int{25, 220, 222, 253, 258, 291, 307, 383, 384, 392, 401} {
		bad := slices.Clone(raw)
		bad[i] ^= 0x10
		if _, _, err := parseMixed(b, 5, bad); err == nil {
			t.Fatalf("accepted mutation at %d", i)
		}
	}
	for _, change := range []func([]byte){
		func(f []byte) { f[243], f[244] = 0x81, 0 }, // classic port number zero
		func(f []byte) { f[383] = 0 },               // classic TX on rapid port
		func(f []byte) { f[392] |= 1 },              // rapid TX on classic port
		func(f []byte) { f[392] |= 12 },             // tripped but forwarding
		func(f []byte) { be.PutUint64(f[384:], 5) }, // overdue migration timer
	} {
		bad := slices.Clone(raw)
		change(bad)
		if _, _, err := parseMixed(b, 5, bad); err == nil {
			t.Fatal("accepted inconsistent migration response")
		}
	}
	// Remove the migration tail and restore the Hello deadline. Only the
	// classic transmission distinguishes this from a valid kind 10 reply.
	live := slices.Clone(raw[:383])
	be.PutUint64(live[300:], 517)
	if _, _, err := parseLive(b.liveBridge, 5, live); err == nil {
		t.Fatal("kind 10 accepted classic transmission")
	}
	live[220], live[221], live[222] = 2, 2, 14
	if _, _, err := parseLive(b.liveBridge, 5, live); err != nil {
		t.Fatalf("kind 10 rejected rapid control case: %v", err)
	}
}
