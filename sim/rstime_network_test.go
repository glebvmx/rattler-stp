// SPDX-License-Identifier: Apache-2.0

package main

import (
	"math"
	"slices"
	"strings"
	"testing"
)

func TestLiveScheduling(t *testing.T) {
	f := examples()[0]
	s := liveNetwork{fixture: f, nodes: make([]liveBridge, 2), queues: make([][]liveArrival, 2), down: []bool{false}}
	for i, b := range f.g.initial {
		s.nodes[i] = liveBridge{
			rapidBridge: rapidBridge{bridge: b, started: true, gates: []portGate{{phase: blocking}}},
			helloAt:     helloTicks, deadline: helloTicks, clocks: []livePort{{epoch: uint64(2 * i)}},
		}
	}
	var tx rapidAction
	tx.port = f.g.initial[0].ports[0].id
	copy(tx.data[:], initialFrame[:])
	tx.data[2], tx.data[3], tx.data[4] = 2, 2, 14
	s.queues[0] = []liveArrival{{at: helloTicks, epoch: 2}}
	s.queues[1] = []liveArrival{{at: helloTicks}}
	if err := s.send(0, []rapidAction{tx}); err != nil {
		t.Fatal(err)
	}
	if got := s.queues[0][1]; got != (liveArrival{helloTicks, 2, tx.data}) {
		t.Fatalf("FIFO order or captured receiving epoch changed: %+v", got)
	}
	if len(s.choices(helloTicks-1)) != 0 {
		t.Fatal("advanced past horizon")
	}
	for i := range s.nodes {
		if got := s.choices(helloTicks); !slices.Equal(got, []scheduled{{helloTicks, advance, i}}) {
			t.Fatalf("deadline %d lost priority: %v", i, got)
		}
		s.nodes[i].deadline += helloTicks
	}
	if got := s.choices(helloTicks); !slices.Equal(got, []scheduled{{helloTicks, receive, 0}, {helloTicks, receive, 1}}) {
		t.Fatalf("expected both FIFO heads: %v", got)
	}
	key := s.key()
	for _, edit := range []func(){
		func() { s.now++ },
		func() { s.nodes[1].clocks[0].tcUntil++ },
		func() { s.nodes[1].clocks[0].flush = true },
		func() { s.nodes[1].clocks[0].epoch++ },
		func() { s.queues[0][1].epoch++ },
		func() { s.queues[0][1].at++ },
		func() { s.queues[0][1].data[35]++ },
	} {
		edit()
		if key == s.key() {
			t.Fatal("key missed a state or queue mutation")
		}
		key = s.key()
	}
	if err := s.fire(nil, scheduled{helloTicks, receive, 0}); err == nil || !strings.Contains(err.Error(), "undiscarded") {
		t.Fatalf("stale receive survived the queue invariant: %v", err)
	}
}

func TestLiveSafety(t *testing.T) {
	f := examples()[1] // crossed parallel links
	s := liveNetwork{fixture: f, nodes: make([]liveBridge, 2), down: []bool{false, false}}
	open := portGate{phase: forwarding, learn: true, forward: true}
	for i, b := range f.g.initial {
		s.nodes[i].rapidBridge = rapidBridge{bridge: b, started: true, gates: []portGate{open, open}}
	}
	if err := s.safe(); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("missed transient forwarding cycle: %v", err)
	}
	s.down[1] = true
	if err := s.safe(); err != nil {
		t.Fatal(err)
	}
	s.down[1] = false
	s.nodes[1].gates[0] = portGate{phase: blocking}
	if err := s.safe(); err != nil {
		t.Fatal(err)
	}
	if runLive(nil, "missing", 1, 0, 1) == nil || runLive(nil, "", 1, 2, math.MaxUint64) == nil ||
		runLive(nil, "", 1, -1, 0) == nil {
		t.Fatal("accepted an unknown case, a wrapping seed range or a negative count")
	}
}

func TestLiveNetworks(t *testing.T) {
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
	pair := examples()[0]
	t.Run("depth", func(t *testing.T) {
		for _, depth := range []int{17, 18} {
			g := newTopology(depth + 1)
			for i := range depth {
				g.connect(i, i+1, 1, 1)
			}
			s, err := bootLive(d, fixture{"chain", g}, nil)
			if err != nil {
				t.Fatal(err)
			}
			const before = 24 * helloTicks
			if err := s.until(d, before); err != nil {
				t.Fatal(err)
			}
			port := s.nodes[depth-1].clocks[1]
			if port.expires != before+1+uint64(18-depth)*256 {
				t.Fatalf("depth %d expiry %+v", depth, port)
			}
			if err := s.until(d, before+1); err != nil {
				t.Fatal(err)
			}
			gate := s.nodes[depth-1].gates[1]
			if depth == 17 {
				if !gate.forward {
					t.Fatal("lost the live child", gate)
				}
				if err := s.settled(); err != nil {
					t.Fatal(err)
				}
			} else if gate.phase != listening {
				t.Fatalf("expected expiry before the next Hello at depth 18, got %+v", gate)
			}
		}
	})
	t.Run("repeatedTC", func(t *testing.T) {
		g := newTopology(5)
		g.connect(0, 1, 1, 1)
		g.connect(0, 4, 1, 1)
		g.connect(1, 2, 1, 1)
		g.connect(1, 3, 1, 1)
		s, err := bootLive(d, fixture{"fork", g}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.checkpoint(d, 12416); err != nil {
			t.Fatal(err)
		}
		if err := s.link(d, 2, true); err != nil {
			t.Fatal(err)
		}
		if err := s.checkpoint(d, 13376); err != nil {
			t.Fatal(err)
		}
		// No more Hello transmissions before the first window ends at 13440.
		if err := s.link(d, 3, true); err != nil {
			t.Fatal(err)
		}
		if got := s.nodes[1].clocks[0].tcUntil; got != 14400 {
			t.Fatalf("second change lost, deadline %d", got)
		}
		if err := s.until(d, 13824); err != nil {
			t.Fatal(err)
		}
		if len(s.queues[1]) != 1 || s.queues[1][0].data[4]&1 == 0 {
			t.Fatal("second TC missing")
		}
		if err := s.fire(d, scheduled{13825, receive, 1}); err != nil {
			t.Fatal(err)
		}
		if !s.nodes[0].clocks[1].flush {
			t.Fatal("root did not flush the other branch")
		}
	})
	t.Run("budget", func(t *testing.T) {
		_, err := searchLive(d, pair, 1)
		if err == nil || !strings.Contains(err.Error(), "budget") || !strings.Contains(err.Error(), "1@c0") {
			t.Fatalf("expected incomplete search with witness, got %v", err)
		}
	})
	t.Run("incarnation", func(t *testing.T) {
		s, err := bootLive(d, pair, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.until(d, helloTicks); err != nil {
			t.Fatal(err)
		}
		for ch, q := range s.queues {
			if len(q) != 1 || q[0].epoch != 0 {
				t.Fatalf("missing in-flight Hello on channel %d", ch)
			}
		}
		if err := s.link(d, 0, true); err != nil {
			t.Fatal(err)
		}
		if err := s.settled(); err != nil {
			t.Fatalf("expected two isolated roots on the cut: %v", err)
		}
		if err := s.link(d, 0, false); err != nil {
			t.Fatal(err)
		}
		for ch, q := range s.queues {
			if len(q) != 1 || q[0].epoch != 2 {
				t.Fatalf("expected only the new advertisement on channel %d: %+v", ch, q)
			}
		}
		if err := s.checkpoint(d, liveInitial); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("campaign", func(t *testing.T) {
		if err := runLive(d, "", 100000, 1000, 1); err != nil {
			t.Fatal(err)
		}
	})
}

// Exercise all ordered pairs of link failures and both repair orders.
// Observe each forest only after allowing stale observations to expire.
func TestRepeatedCuts(t *testing.T) {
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
	const interval = 32 * helloTicks
	for first := range 3 {
		for second := range 3 {
			if first == second {
				continue
			}
			for _, order := range [][2]int{{first, second}, {second, first}} {
				s, err := bootLive(d, examples()[2], nil)
				if err != nil {
					t.Fatal(err)
				}
				if err := s.checkpoint(d, liveInitial); err != nil {
					t.Fatal(err)
				}
				for i, link := range []int{first, second, order[0], order[1]} {
					if err := s.link(d, link, i < 2); err != nil {
						t.Fatal(err)
					}
					if err := s.checkpoint(d, s.now+interval); err != nil {
						t.Fatalf("cuts %d %d repair %v step %d: %v", first, second, order, i, err)
					}
				}
			}
		}
	}
}
