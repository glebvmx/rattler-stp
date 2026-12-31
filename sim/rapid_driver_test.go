// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
)

func TestRapidDriver(t *testing.T) {
	if testing.Short() {
		t.Skip("integration requires STP_DRIVER")
	}
	d, err := openDriver()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.close(); err != nil {
			t.Error(err)
		}
	})
	const p, q = 0x8001, 0x8002
	const proposal, agreement = 0x0e, 0x78
	root := rapidBridge{bridge: examples()[0].g.initial[0]}
	pair := rapidBridge{bridge: examples()[0].g.initial[1]}
	two := rapidBridge{bridge: examples()[2].g.initial[1]}
	open := portGate{phase: forwarding, learn: true, forward: true}
	var offer [36]byte
	copy(offer[:], initialFrame[:])
	offer[2], offer[3], offer[4] = 2, 2, proposal
	ack := func(f [36]byte) [36]byte {
		f[4] = agreement
		return f
	}
	apply := func(t *testing.T, b rapidBridge, e event) (rapidBridge, []rapidAction) {
		t.Helper()
		next, tx, err := d.rapidStep(b, e)
		if err != nil || !next.started || next.now != e.now {
			t.Fatalf("event %+v returned %+v, %v", e, next, err)
		}
		return next, tx
	}
	reject := func(t *testing.T, b rapidBridge, e event, want error) {
		t.Helper()
		next, tx, err := d.rapidStep(b, e)
		if !errors.Is(err, want) || len(tx) != 0 || !reflect.DeepEqual(next, b) {
			t.Fatalf("expected %v without transition for %+v, got %+v, tx %v, error %v", want, e, next, tx, err)
		}
	}
	codec := func(data []byte) ([]byte, error) {
		return d.call(bridge{}, event{kind: 8, data: data})
	}

	t.Run("codec", func(t *testing.T) {
		// Exercise all flag octets independently of the negotiation profile.
		r := rand.New(rand.NewPCG(7, 1))
		for i := range 1024 {
			f := offer
			f[4] = byte(i)
			be.PutUint64(f[5:], r.Uint64())
			be.PutUint32(f[13:], r.Uint32())
			be.PutUint64(f[17:], r.Uint64())
			port := uint16(r.Uint32()&0xf000 | (1 + r.Uint32N(4095)))
			if i == 0 {
				port = 0x8100
			}
			be.PutUint16(f[25:], port)
			maxAge := 1 + r.Uint32N(math.MaxUint16)
			be.PutUint16(f[27:], uint16(r.Uint32N(maxAge)))
			be.PutUint16(f[29:], uint16(maxAge))
			be.PutUint16(f[31:], uint16(r.Uint32()))
			be.PutUint16(f[33:], uint16(r.Uint32()))
			if got, err := codec(f[:]); err != nil || !bytes.Equal(got, f[:]) {
				t.Fatalf("case %d expected %x, got %x, %v", i, f, got, err)
			}
		}
		bad := func(data []byte) {
			t.Helper()
			if _, err := codec(data); !errors.Is(err, invalid) {
				t.Fatalf("malformed RST BPDU %x returned %v", data, err)
			}
		}
		for cut := range len(offer) {
			bad(offer[:cut])
		}
		bad(append(offer[:], 0))
		for _, edit := range [][2]byte{{0, 1}, {1, 1}, {2, 0}, {2, 3}, {3, 0}, {3, 0x80}, {26, 0}, {27, 20}, {27, 21}, {35, 1}} {
			f := offer
			f[edit[0]] = edit[1]
			bad(f[:])
		}
	})

	t.Run("versions", func(t *testing.T) {
		if _, err := codec(initialFrame[:]); !errors.Is(err, invalid) {
			t.Fatalf("rapid codec accepted classic configuration, error %v", err)
		}
		for _, kind := range []byte{canonicalize, receive} {
			if _, err := d.call(pair.bridge, event{kind, 0, p, offer[:]}); !errors.Is(err, invalid) {
				t.Fatalf("classic kind %d accepted RST BPDU, error %v", kind, err)
			}
		}
		b, _ := apply(t, pair, event{kind: start})
		reject(t, b, event{receive, 0, p, initialFrame[:]}, invalid)
		legacy, _, err := d.step(pair.bridge, event{receive, 0, p, initialFrame[:]})
		if err != nil || legacy.root != root.id || legacy.parent != p || legacy.cost != 3 {
			t.Fatalf("classic election after rapid traffic %+v, %v", legacy, err)
		}
	})

	t.Run("handshake", func(t *testing.T) {
		a, tx := apply(t, root, event{kind: start})
		b, _ := apply(t, pair, event{kind: start})
		if !slices.Equal(tx, []rapidAction{{p, offer}}) || a.roles[0] != designated || a.gates[0] != (portGate{phase: listening, due: 3840}) {
			t.Fatalf("initial proposal %+v tx %v", a, tx)
		}
		b, tx = apply(t, b, event{receive, 1, p, tx[0].data[:]})
		if b.root != a.id || b.cost != 3 || b.parent != p || b.roles[0] != rootPort ||
			b.gates[0] != open || !slices.Equal(tx, []rapidAction{{p, ack(offer)}}) {
			t.Fatalf("root port did not agree %+v tx %v", b, tx)
		}
		a, tx = apply(t, a, event{receive, 2, p, tx[0].data[:]})
		if a.gates[0] != open || a.roles[0] != designated || a.ports[0].present || len(tx) != 0 {
			t.Fatalf("agreement did not open designated port %+v tx %v", a, tx)
		}
	})

	t.Run("sync", func(t *testing.T) {
		b, tx := apply(t, two, event{kind: start})
		old := ack(tx[1].data)
		b, _ = apply(t, b, event{receive, 1, q, old[:]})
		if b.gates[1] != open {
			t.Fatal("downstream port never opened")
		}
		down := offer
		be.PutUint32(down[13:], 4)
		be.PutUint64(down[17:], b.id)
		be.PutUint16(down[25:], q)
		fresh := ack(down)
		// A repeated proposal on the root port must also synchronize q.
		for _, tick := range []uint64{2, 5} {
			b, tx = apply(t, b, event{receive, tick, p, offer[:]})
			wait := portGate{phase: listening, since: tick, due: tick + 3840}
			if !slices.Equal(b.gates, []portGate{open, wait}) || len(tx) != 2 ||
				!slices.Contains(tx, rapidAction{p, ack(offer)}) || !slices.Contains(tx, rapidAction{q, down}) {
				t.Fatalf("synchronization failed %+v tx %v", b, tx)
			}
			b, tx = apply(t, b, event{receive, tick + 1, q, old[:]})
			if b.gates[1] != wait || len(tx) != 0 {
				t.Fatalf("accepted previous root's agreement %+v tx %v", b, tx)
			}
			b, tx = apply(t, b, event{receive, tick + 2, q, fresh[:]})
			if b.gates[1] != open || len(tx) != 0 {
				t.Fatalf("re-proposal did not complete %+v tx %v", b, tx)
			}
		}
	})

	t.Run("stale", func(t *testing.T) {
		b, _ := apply(t, root, event{kind: start})
		// Change each echoed identity or path field independently.
		for _, i := range []int{12, 16, 24, 26} {
			f := ack(offer)
			f[i]++
			got, tx := apply(t, b, event{receive, 0, p, f[:]})
			if !reflect.DeepEqual(got, b) || len(tx) != 0 {
				t.Fatalf("mismatch at byte %d changed state %+v tx %v", i, got, tx)
			}
		}
	})

	t.Run("fallback", func(t *testing.T) {
		b, _ := apply(t, root, event{kind: start})
		// A real peer must be observed before entering Learning.
		peer := offer
		be.PutUint64(peer[5:], pair.id)
		be.PutUint64(peer[17:], pair.id)
		b, _ = apply(t, b, event{receive, 1, p, peer[:]})
		// Process an expiring deadline before a same-tick arrival. A
		// matching echo can still complete the exchange while Learning.
		reply := ack(offer)
		reject(t, b, event{receive, 3840, p, reply[:]}, invalid)
		learningPort, _ := apply(t, b, event{kind: advance, now: 3840})
		fast, _ := apply(t, learningPort, event{receive, 3840, p, reply[:]})
		if fast.gates[0] != open {
			t.Fatal("agreement while learning did not cancel the timer")
		}
		for _, step := range []struct {
			tick uint64
			want portGate
		}{
			{3839, portGate{phase: listening, due: 3840}},
			{3840, portGate{phase: learning, since: 3840, due: 7680, learn: true}},
			{7679, portGate{phase: learning, since: 3840, due: 7680, learn: true}},
			{7680, open},
		} {
			next, tx := apply(t, b, event{kind: advance, now: step.tick})
			if next.gates[0] != step.want || len(tx) != 0 {
				t.Fatalf("tick %d got %+v tx %v", step.tick, next, tx)
			}
			b = next
		}
	})

	t.Run("roles", func(t *testing.T) {
		b, tx := apply(t, two, event{kind: start})
		self, _ := apply(t, b, event{receive, 0, q, tx[0].data[:]})
		if !slices.Equal(self.roles, []byte{designated, 3}) || self.gates[1] != (portGate{phase: blocking}) {
			t.Fatalf("missing backup role %+v", self)
		}
		// Lower sender Port ID wins the equal-cost tie on the second arrival.
		other := offer
		be.PutUint16(other[25:], q)
		b, _ = apply(t, b, event{receive, 1, p, other[:]})
		b, _ = apply(t, b, event{receive, 2, q, offer[:]})
		if b.parent != q || !slices.Equal(b.roles, []byte{blocked, rootPort}) ||
			!slices.Equal(b.gates, []portGate{{phase: blocking}, open}) {
			t.Fatalf("old root port should be alternate %+v", b)
		}
		// Port number 256 is legal in the 12-bit rapid port space.
		high := rapidBridge{bridge: bridge{id: pair.id, ports: []port{{id: 0x8100, cost: 4}}}}
		high, _ = apply(t, high, event{kind: start})
		be.PutUint16(other[25:], 0x8200)
		high, _ = apply(t, high, event{receive, 1, 0x8100, other[:]})
		high, _ = apply(t, high, event{kind: advance, now: 2})
		if high.parent != 0x8100 || high.cost != 4 || high.gates[0] != open {
			t.Fatalf("lost high port bits %+v", high)
		}
	})

	t.Run("invalid", func(t *testing.T) {
		reject(t, pair, event{kind: advance}, invalid)
		reject(t, pair, event{receive, 0, p, offer[:]}, invalid)
		b, _ := apply(t, pair, event{kind: start, now: 1})
		for _, ports := range [][]port{
			{{id: 0x8000, cost: 1}},
			{{id: p, cost: 0}},
			{{id: p, cost: 1}, {id: 0x9001, cost: 2}},
			{{id: q, cost: 1}, {id: p, cost: 1}},
		} {
			reject(t, rapidBridge{bridge: bridge{id: pair.id, ports: ports}}, event{kind: start}, invalid)
		}
		for _, g := range []portGate{{phase: blocking}, {phase: listening, since: 1, due: 3840}, {phase: forwarding, due: 1}} {
			bad := b
			bad.gates = []portGate{g}
			reject(t, bad, event{kind: advance, now: 2}, invalid)
		}
		req, err := b.request(event{kind: advance, now: 2})
		if err != nil {
			t.Fatal(err)
		}
		for n := range len(req.data) {
			if _, err := d.call(bridge{}, event{9, 2, 0, req.data[:n]}); !errors.Is(err, invalid) {
				t.Fatalf("accepted truncated state with %d bytes", n)
			}
		}
		for _, e := range []event{
			{kind: start, now: 1}, {kind: advance, now: 0}, {kind: advance, now: 3842},
			{receive, 0, p, offer[:]}, {receive, 1, q, offer[:]}, {receive, 1, p, offer[:35]},
		} {
			reject(t, b, e, invalid)
		}
		for _, i := range []int{2, 3, 4, 28, 30, 32, 34, 35} {
			bad := offer
			bad[i]++
			reject(t, b, event{receive, 1, p, bad[:]}, invalid)
		}
	})

	t.Run("overflow", func(t *testing.T) {
		const end = uint64(math.MaxUint64)
		reject(t, pair, event{kind: start, now: end - 3839}, overflow)
		last, _ := apply(t, pair, event{kind: start, now: end - 3840})
		if last.gates[0].due != end {
			t.Fatal("lost last representable deadline")
		}
		reject(t, last, event{kind: advance, now: end}, overflow)
		b, _ := apply(t, pair, event{kind: start})
		f := offer
		be.PutUint64(f[5:], root.id-1)
		be.PutUint32(f[13:], math.MaxUint32-3)
		next, _ := apply(t, b, event{receive, 1, p, f[:]})
		if next.cost != math.MaxUint32 {
			t.Fatalf("incorrect maximum path cost %d", next.cost)
		}
		f[16]++
		reject(t, b, event{receive, 1, p, f[:]}, overflow)
	})
}
