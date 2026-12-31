// SPDX-License-Identifier: Apache-2.0

package main

import (
	"math"
	"slices"
	"strings"
	"testing"
)

func TestRapidSafety(t *testing.T) {
	g := examples()[1].g // Crossed parallel links; the lower sender port wins.
	open := portGate{phase: forwarding, learn: true, forward: true}
	wait := portGate{phase: listening, due: 3840}
	closed := portGate{phase: blocking}
	a, b := g.initial[0], g.initial[1]
	a.root, a.roles = a.id, []byte{designated, designated}
	b.root, b.cost, b.parent, b.roles = a.id, 4, b.ports[1].id, []byte{blocked, rootPort}
	s := rapidNetwork{nodes: []rapidBridge{
		{bridge: a, started: true, gates: []portGate{open, wait}},
		{bridge: b, started: true, gates: []portGate{closed, open}},
	}, queues: make([][][36]byte, len(g.to))}
	o := reference(g)
	if err := s.safe(g); err != nil {
		t.Fatal(err)
	}
	if err := s.settled(g, o, true); err != nil {
		t.Fatal(err)
	}
	if err := s.settled(g, o, false); err == nil {
		t.Fatal("waiting Designated port accepted after two delays")
	}
	s.nodes[0].gates[0] = wait
	if err := s.settled(g, o, true); err == nil {
		t.Fatal("timer-dependent tree link accepted")
	}
	s.nodes[0].gates[0], s.nodes[0].gates[1] = open, open
	if err := s.settled(g, o, false); err != nil {
		t.Fatal(err)
	}
	key := s.key()
	branch := s.clone()
	branch.queues[0] = append(branch.queues[0], [36]byte{4: 0x78})
	if key == branch.key() || key != s.key() {
		t.Fatal("queue absent from key or branch mutated parent")
	}
	queued := branch.key()
	branch.queues[0][0][35] = 1
	if queued == branch.key() {
		t.Fatal("final frame octet absent from key")
	}
	s.nodes[1].gates[0] = portGate{phase: learning, learn: true, due: 7680}
	if key == s.key() {
		t.Fatal("gate absent from key")
	}
	for _, role := range []byte{blocked, 3} {
		s.nodes[1].roles[0] = role
		if err := s.safe(g); err == nil {
			t.Fatalf("accepted learning with role %d", role)
		}
	}
	s.nodes[1].roles[0], s.nodes[1].gates[0] = designated, open
	if err := s.safe(g); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("missed parallel forwarding cycle: %v", err)
	}
	if runRapid(nil, "pair", "1,", 1, 0, 1) == nil || runRapid(nil, "", "0", 1, 0, 1) == nil ||
		runRapid(nil, "", "", 1, 2, math.MaxUint64) == nil {
		t.Fatal("accepted invalid replay or wrapping seed range")
	}
}

func TestRapidNetworks(t *testing.T) {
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
	t.Run("budget", func(t *testing.T) {
		_, err := searchRapid(d, pair, 1)
		if err == nil || !strings.Contains(err.Error(), "budget") || !strings.Contains(err.Error(), "-mode rstp -case pair -replay 0") {
			t.Fatalf("expected incomplete search with witness, got %v", err)
		}
	})
	t.Run("stall", func(t *testing.T) {
		for _, prefix := range [][]int{nil, {1}} {
			s, path, err := simulateRapid(d, pair.g, prefix, nil, true)
			if err != nil || !slices.Equal(path, prefix) || len(s.queues[0]) == 0 || s.nodes[0].now != 7680 || s.nodes[1].now != 7680 {
				t.Fatalf("stall %v: %v %v", prefix, path, err)
			}
			if err := runRapid(d, "pair", rapidReplay(path, true), 100, 0, 1); err != nil {
				t.Fatal(err)
			}
		}
		if err := runRapid(d, "triangle", "3,2,3,0,5,1,1,4,4,4,stall", 100, 0, 1); err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"stall,1", "1,0,1,stall", "0,,stall"} {
			if runRapid(d, "pair", bad, 100, 0, 1) == nil {
				t.Fatalf("accepted %s", bad)
			}
		}
	})
	t.Run("trace", func(t *testing.T) {
		s, path, err := simulateRapid(d, pair.g, []int{1}, nil, false)
		if err != nil || rapidTrace(path) != "1,0,1" {
			t.Fatalf("pair trace %v: %v", path, err)
		}
		end, again, err := simulateRapid(d, pair.g, path, nil, false)
		if err != nil || !slices.Equal(path, again) || end.key() != s.key() {
			t.Fatalf("trace replay diverged: %v", err)
		}
		for _, prefix := range [][]int{{0, 0}, {1, 0, 1, 0}} {
			if _, _, err := simulateRapid(d, pair.g, prefix, nil, false); err == nil {
				t.Fatalf("accepted unavailable delivery %v", prefix)
			}
		}
	})
	t.Run("campaign", func(t *testing.T) {
		if err := runRapid(d, "", "", 100000, 1000, 1); err != nil {
			t.Fatal(err)
		}
	})
}
