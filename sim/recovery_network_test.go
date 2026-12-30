// SPDX-License-Identifier: Apache-2.0

package main

import (
	"math"
	"strings"
	"testing"
)

// A snapshot with one closed endpoint. No timers or queued packets can
// change it, so an incomplete cut must also fail the horizon check.
func recoverySnapshot(g *topology, spare int) liveNetwork {
	s := liveNetwork{fixture: fixture{"recovery", g}, nodes: make([]liveBridge, len(g.initial)),
		down: make([]bool, len(g.to)/2), now: liveInitial}
	for i, b := range g.initial {
		s.nodes[i].gates = make([]portGate, len(b.ports))
		for p := range b.ports {
			s.nodes[i].gates[p] = portGate{phase: forwarding, learn: true, forward: true}
		}
	}
	x := g.to[2*spare]
	s.nodes[x.node].gates[x.port] = portGate{phase: blocking}
	return s
}

func TestRecoveryPremises(t *testing.T) {
	s := recoverySnapshot(examples()[2].g, 2)
	if _, err := freezeRecovery(s, 2); err == nil {
		t.Fatal("accepted a cut on the nonconducting spare")
	}
	c, err := freezeRecovery(s, 0)
	if err != nil || c.spare != 2 || !c.base[1] {
		t.Fatalf("unexpected cut %+v: %v", c, err)
	}
	if _, err := c.observe(s); err == nil {
		t.Fatal("accepted the missing physical cut")
	}
	s.down[0] = true
	if full, err := c.observe(s); err != nil || full {
		t.Fatalf("one-ended spare counted as restored: %v", err)
	}
	if _, err := c.follow(nil, &s, liveCut); err == nil || !strings.Contains(err.Error(), "horizon") {
		t.Fatalf("expected incomplete restoration, got %v", err)
	}
	x := s.g.to[2*c.spare]
	s.nodes[x.node].gates[x.port] = portGate{phase: forwarding, learn: true, forward: true}
	if full, err := c.observe(s); err != nil || !full {
		t.Fatalf("restored tree rejected: %v", err)
	}
	c.base[1] = false
	if _, err := c.observe(s); err == nil {
		t.Fatal("accepted a conducting cable outside the frozen set")
	}

	// A spare inside a triangle cannot replace its link to a leaf.
	g := newTopology(4)
	g.connect(0, 1, 1, 1)
	g.connect(1, 2, 1, 1)
	g.connect(2, 0, 1, 1)
	g.connect(2, 3, 1, 1)
	if _, err := freezeRecovery(recoverySnapshot(g, 2), 3); err == nil || !strings.Contains(err.Error(), "cross") {
		t.Fatalf("accepted a spare within one component: %v", err)
	}
	if runRecovery(nil, -1, 0) == nil || runRecovery(nil, 2, math.MaxUint64) == nil {
		t.Fatal("accepted negative count or wrapping seed range")
	}
}

func TestRecovery(t *testing.T) {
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
	if err := runRecovery(d, 1000, 1); err != nil {
		t.Fatal(err)
	}
}
