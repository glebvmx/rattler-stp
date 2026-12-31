// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"math"
	"slices"
	"testing"
)

// Build expected wire images without asking the Rattler driver to encode them.
func auditFrame(root uint64, cost uint32, sender uint64, port uint16, age uint16, flags byte) (f [36]byte) {
	f[2], f[3], f[4] = 2, 2, flags
	be.PutUint64(f[5:], root)
	be.PutUint32(f[13:], cost)
	be.PutUint64(f[17:], sender)
	be.PutUint16(f[25:], port)
	be.PutUint16(f[27:], age)
	be.PutUint16(f[29:], 5120)
	be.PutUint16(f[31:], 512)
	be.PutUint16(f[33:], 3840)
	return
}

func TestAudit(t *testing.T) {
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
	drain := func(t *testing.T, s *rapidNetwork, g *topology, tick uint64) {
		t.Helper()
		// Deliver the original queued frames. All tree links must recover.
		for n := 0; ; n++ {
			ch := slices.IndexFunc(s.queues, func(x [][36]byte) bool { return len(x) > 0 })
			if ch < 0 {
				break
			}
			if n >= 100 {
				t.Fatal("exchanges did not drain")
			}
			x := g.to[ch]
			frame := s.queues[ch][0]
			s.queues[ch] = s.queues[ch][1:]
			if err := s.apply(d, g, x.node, event{receive, tick, s.nodes[x.node].ports[x.port].id, frame[:]}); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.settled(g, reference(g), true); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("silent", func(t *testing.T) {
		for _, f := range examples()[1:3] {
			s, err := bootRapid(d, f.g)
			if err != nil {
				t.Fatal(err)
			}
			// Leave every initial advertisement queued across both delays.
			for _, tick := range []uint64{3840, 7680, 11520} {
				for i := range s.nodes {
					if err := s.apply(d, f.g, i, event{kind: advance, now: tick}); err != nil {
						t.Fatal(err)
					}
					for _, g := range s.nodes[i].gates {
						if g.learn || g.forward || g.due != tick+3840 {
							t.Fatalf("%s at %d silent gate %+v", f.name, tick, g)
						}
					}
				}
			}
			drain(t, &s, f.g, 11521)
		}
	})
	t.Run("partial", func(t *testing.T) {
		g := examples()[2].g
		s, err := bootRapid(d, g)
		if err != nil {
			t.Fatal(err)
		}
		for _, ch := range []int{3, 2, 3, 0, 5, 1, 1, 4, 4, 4} {
			if len(s.queues[ch]) == 0 {
				t.Fatalf("missing packet %d", ch)
			}
			if err := s.deliver(d, g, ch); err != nil {
				t.Fatal(err)
			}
		}
		if len(s.queues[2]) == 0 || len(s.queues[3]) == 0 {
			t.Fatal("missing delayed cross-link proposals")
		}
		for _, tick := range []uint64{3840, 7680} {
			for i := range s.nodes {
				if err := s.apply(d, g, i, event{kind: advance, now: tick}); err != nil {
					t.Fatalf("tick %d node %d: %v", tick, i, err)
				}
			}
		}
		for _, ep := range g.to[2:4] {
			gate := s.nodes[ep.node].gates[ep.port]
			if gate.learn || gate.forward {
				t.Fatalf("stale proposal authorized %+v", gate)
			}
		}
		drain(t, &s, g, 7681)
	})
	t.Run("sharedPorts", func(t *testing.T) {
		// Two attachments to the same LAN could both open after hearing
		// only the other bridge, while our own frames are still in flight.
		a := rapidBridge{bridge: bridge{id: 1, ports: []port{{id: p, cost: 7}, {id: q, cost: 7}}}, shared: true}
		b := rapidBridge{bridge: bridge{id: 2, ports: []port{{id: p, cost: 7}}}, shared: true}
		_, tx, err := d.rapidStep(b, event{kind: start})
		if err != nil || len(tx) != 1 || tx[0].data[4] != 12 {
			t.Fatal(tx, err)
		}
		a, out, err := d.rapidStep(a, event{kind: start})
		if errors.Is(err, invalid) && len(out) == 0 {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range []event{{receive, 0, p, tx[0].data[:]}, {receive, 0, q, tx[0].data[:]}, {advance, 3840, 0, nil}, {advance, 7680, 0, nil}} {
			a, _, err = d.rapidStep(a, e)
			if err != nil {
				t.Fatal(err)
			}
		}
		t.Fatalf("accepted multiple shared attachments at tick %d: forwarding=%t,%t", a.now, a.gates[0].forward, a.gates[1].forward)
	})
	t.Run("broadcast", func(t *testing.T) {
		// One shared segment. Deliver each actual advertisement to every
		// other endpoint before advancing any bridge clock.
		var nodes [3]rapidBridge
		var frames [3][36]byte
		for i := range nodes {
			b := rapidBridge{bridge: bridge{id: uint64(i + 1), ports: []port{{id: p, cost: 7}}}, shared: true}
			next, tx, err := d.rapidStep(b, event{kind: start})
			if err != nil || len(tx) != 1 || tx[0].data[4] != 12 {
				t.Fatalf("start %d: %v %v", i, tx, err)
			}
			nodes[i] = next
			frames[i] = tx[0].data
		}
		for sender := range nodes {
			for i := range nodes {
				if i == sender {
					continue
				}
				next, tx, err := d.rapidStep(nodes[i], event{receive, 0, p, frames[sender][:]})
				if err != nil || len(tx) != 0 || next.gates[0].learn || next.gates[0].forward {
					t.Fatalf("%d -> %d: %+v %v %v", sender, i, next, tx, err)
				}
				nodes[i] = next
			}
		}
		for _, tick := range []uint64{3839, 3840, 7679, 7680} {
			for i := range nodes {
				next, tx, err := d.rapidStep(nodes[i], event{kind: advance, now: tick})
				want := byte(rootPort)
				if i == 0 {
					want = designated
				}
				if err != nil || len(tx) != 0 || next.root != 1 || next.roles[0] != want || next.gates[0].learn != (tick >= 3840) || next.gates[0].forward != (tick >= 7680) {
					t.Fatalf("tick %d node %d: %+v %v %v", tick, i, next, tx, err)
				}
				nodes[i] = next
			}
		}
	})
	t.Run("shared", func(t *testing.T) {
		// Three one-port bridges share the same LAN. A Proposal selects
		// the root but cannot cause an Agreement or skip either wait.
		for id := uint64(1); id <= 3; id++ {
			b := rapidBridge{bridge: bridge{id: id, ports: []port{{id: p, cost: 7}}}, shared: true}
			b, tx, err := d.rapidStep(b, event{kind: start})
			if err != nil || !slices.Equal(tx, []rapidAction{{p, auditFrame(id, 0, id, p, 0, 12)}}) {
				t.Fatalf("start %v %v", tx, err)
			}
			peer := uint64(1)
			if id == 1 {
				peer = 2
			}
			incoming := auditFrame(peer, 0, peer, p, 0, 14)
			echo := auditFrame(id, 0, id, p, 0, 120)
			role := byte(rootPort)
			since := uint64(1)
			if id == 1 {
				role = designated
				since = 0
			}
			for _, e := range []event{{receive, 1, p, incoming[:]}, {receive, 2, p, echo[:]}, {advance, since + 3840, 0, nil}, {advance, since + 7680, 0, nil}} {
				b, tx, err = d.rapidStep(b, e)
				if err != nil || len(tx) != 0 || b.root != 1 || b.roles[0] != role || b.gates[0].learn != (e.now >= since+3840) || b.gates[0].forward != (e.now >= since+7680) {
					t.Fatalf("id=%d event=%+v got %+v tx=%v err=%v", id, e, b, tx, err)
				}
			}
		}
	})
	t.Run("clockLimit", func(t *testing.T) {
		const now = uint64(math.MaxUint64 - 1024)
		b := liveBridge{rapidBridge: rapidBridge{bridge: bridge{id: 2, ports: []port{{id: p, cost: 1}}}}}
		b, _, err := differentialStep(d, b, event{kind: start, now: now}, 0)
		if err != nil {
			t.Fatal(err)
		}
		f := auditFrame(1, 0, 1, p, 5119, 14)
		e := event{receive, now, p, f[:]}
		next, _, err := differentialStep(d, b, e, 0)
		if err != nil || next.clocks[0].expires != now+1 || next.clocks[0].tcUntil != math.MaxUint64 {
			t.Fatalf("clock %+v %v", next, err)
		}
		if err := checkLiveClock(b, next, e); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("learning", func(t *testing.T) {
		// Independent single Designated port model. No Agreement, the peer
		// supplies a periodic Root heartbeat. Compare every gate, clock and TX.
		b := liveBridge{rapidBridge: rapidBridge{bridge: bridge{id: 1, ports: []port{{id: p, cost: 7}}}}}
		heartbeat := auditFrame(1, 7, 2, p, 256, 8)
		var expiry uint64
		for tick := uint64(0); tick <= 8192; tick++ {
			e := event{kind: advance, now: tick}
			switch {
			case tick == 0:
				e.kind = start
			case tick%512 == 1 && tick != 7681:
				e = event{receive, tick, p, heartbeat[:]}
				expiry = tick + 1536
			case tick%512 == 0 || tick == 3841 || tick == 7681:
			default:
				continue
			}
			next, tx, err := differentialStep(d, b, e, 0)
			if err != nil {
				t.Fatalf("tick %d: %v", tick, err)
			}
			gate := portGate{phase: blocking}
			flags := byte(14)
			clock := livePort{expires: expiry}
			due := (tick/512 + 1) * 512
			switch {
			case tick >= 7681:
				gate = portGate{phase: forwarding, learn: true, forward: true}
				flags = 61
				clock.tcUntil = 8705
				clock.flush = tick == 7681
			case tick >= 3841:
				gate = portGate{phase: learning, since: 3841, due: 7681, learn: true}
				flags = 28
			case tick >= 1:
				gate = portGate{phase: listening, since: 1, due: 3841}
			}
			var want []rapidAction
			if tick%512 == 0 {
				want = []rapidAction{{p, auditFrame(1, 0, 1, p, 0, flags)}}
			}
			if next.now != tick || next.root != 1 || next.cost != 0 || next.parent != 0 || next.roles[0] != designated || next.ports[0].present || next.gates[0] != gate || next.clocks[0] != clock || next.helloAt != due || next.deadline != minNonzero(due, gate.due) || !slices.Equal(tx, want) {
				t.Fatalf("tick %d got %+v %x want %+v %+v %x", tick, next, tx, gate, clock, want)
			}
			b = next
		}
	})
	t.Run("roles", func(t *testing.T) {
		// Compare both arrival orders with hand-derived winners. The two
		// advertisements carry zero root cost, so the losing live port blocks.
		for _, tc := range []struct {
			left, right, other uint16
			sender             uint64
			winner             int
		}{
			{4, 8, p, 1, 0}, {8, 4, p, 1, 1}, {4, 4, p, 1, 0}, {4, 4, p, 2, 1}, {4, 4, q, 1, 1},
		} {
			for _, first := range []int{0, 1} {
				ids := [2]uint16{p, q}
				frames := [2][36]byte{auditFrame(1, 0, tc.sender, tc.other, 0, 14), auditFrame(1, 0, 1, p, 0, 14)}
				b := liveBridge{rapidBridge: rapidBridge{bridge: bridge{id: 5, ports: []port{{id: p, cost: tc.left}, {id: q, cost: tc.right}}}}}
				b, _, err := differentialStep(d, b, event{kind: start}, 0)
				if err != nil {
					t.Fatal(err)
				}
				for k, i := range []int{first, 1 - first} {
					b, _, err = differentialStep(d, b, event{receive, uint64(k + 1), ids[i], frames[i][:]}, 0)
					win := tc.winner
					if k == 0 {
						win = i
					}
					if err != nil || b.root != 1 || b.parent != ids[win] || b.cost != uint32(b.ports[win].cost) || b.roles[win] != rootPort || !b.gates[win].forward || b.gates[1-win].forward || k == 1 && b.roles[1-win] != blocked {
						t.Fatalf("case %+v order %d step %d: %+v %v", tc, first, k, b, err)
					}
				}
				b, _, err = differentialStep(d, b, event{disable, 3, ids[tc.winner], nil}, 0)
				if err != nil || b.parent != ids[1-tc.winner] || b.gates[tc.winner].phase != disabled || b.gates[1-tc.winner].forward {
					t.Fatalf("disable %+v: %+v %v", tc, b, err)
				}
			}
		}
	})
	t.Run("refresh", func(t *testing.T) {
		// Short remaining lifetime: rearm just before expiry. The superseded
		// deadline must have no effect. Process the new deadline before RX.
		f := auditFrame(1, 0, 1, p, 5116, 14)
		b := liveBridge{rapidBridge: rapidBridge{bridge: bridge{id: 2, ports: []port{{id: p, cost: 1}}}}}
		for _, tc := range []struct {
			e       event
			end     uint64
			wantErr error
		}{
			{event{kind: start}, 0, nil}, {event{receive, 1, p, f[:]}, 5, nil},
			{event{receive, 4, p, f[:]}, 8, nil}, {event{kind: advance, now: 5}, 8, nil},
			{event{kind: advance, now: 7}, 8, nil}, {event{receive, 8, p, f[:]}, 8, invalid},
			{event{kind: advance, now: 9}, 8, invalid}, {event{kind: advance, now: 8}, 0, nil},
			{event{receive, 9, p, f[:]}, 13, nil},
		} {
			next, tx, err := differentialStep(d, b, tc.e, 0)
			if err != nil && tc.wantErr == nil {
				t.Fatalf("tick %d: %v", tc.e.now, err)
			}
			if !errors.Is(err, tc.wantErr) || err != nil && len(tx) != 0 || next.clocks[0].expires != tc.end || next.gates[0].forward != (tc.end != 0) || next.ports[0].present != (tc.end != 0) {
				t.Fatalf("%+v got %+v %v", tc, next, err)
			}
			b = next
		}
	})
}

func minNonzero(hello, gate uint64) uint64 {
	if gate != 0 && gate < hello {
		return gate
	}
	return hello
}
