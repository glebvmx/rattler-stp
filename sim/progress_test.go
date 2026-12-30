// SPDX-License-Identifier: Apache-2.0

package main

import (
	"math"
	"math/big"
	"slices"
	"testing"
)

func TestProgressPotential(t *testing.T) {
	// Two maximal labels and two packets need more than 104 bits.
	maximum := bridge{root: math.MaxUint64, cost: math.MaxUint32}
	s := network{nodes: []bridge{maximum, maximum}, queues: [][]bpdu{{{}, {}}}}
	want := new(big.Int).Lsh(big.NewInt(1), 105)
	want.Sub(want, big.NewInt(510))
	if got := s.potential(); got.Cmp(want) != 0 {
		t.Fatalf("potential %s, want %s", got, want)
	}
	// Even the smallest rank improvement pays for 255 sends after one dequeue.
	before := network{nodes: []bridge{{root: math.MaxUint64}}, queues: [][]bpdu{{{}}}}
	after := network{nodes: []bridge{{root: math.MaxUint64 - 1, cost: math.MaxUint32}}, queues: [][]bpdu{make([]bpdu, 255)}}
	if diff := new(big.Int).Sub(before.potential(), after.potential()); diff.Cmp(big.NewInt(2)) != 0 {
		t.Fatalf("boundary decrease %s, want 2", diff)
	}
}

func progressFrame(b bridge, p int) bpdu {
	f := initialFrame
	be.PutUint64(f[5:], b.root)
	be.PutUint32(f[13:], b.cost)
	be.PutUint64(f[17:], b.id)
	be.PutUint16(f[25:], b.ports[p].id)
	return f
}

func progressBoot(g *topology) network {
	s := network{slices.Clone(g.initial), make([][]bpdu, len(g.to))}
	for i := range s.nodes {
		b := &s.nodes[i]
		b.root = b.id
		b.ports = slices.Clone(b.ports)
		b.roles = make([]byte, len(b.ports))
		for j, ch := range g.route[i] {
			b.roles[j] = designated
			s.queues[ch] = []bpdu{progressFrame(*b, j)}
		}
	}
	return s
}

// The middle bridge hears the root. Both the original advertisement and
// the fresh one are now in flight towards the last bridge.
func progressChain() (*topology, network, network) {
	g := chainTopology()
	before, after := progressBoot(g), progressBoot(g)
	m := &after.nodes[1]
	m.root, m.cost, m.parent = after.nodes[0].id, uint32(m.ports[0].cost), m.ports[0].id
	m.roles[0] = rootPort
	m.ports[0].present, m.ports[0].best = true, after.queues[0][0]
	after.queues[0] = nil
	after.queues[2] = append(after.queues[2], progressFrame(*m, 1))
	return g, before, after
}

func TestProgressSnapshot(t *testing.T) {
	for _, f := range examples() {
		if err := f.g.checkProgress(progressBoot(f.g)); err != nil {
			t.Fatalf("boot %s: %v", f.name, err)
		}
	}
	for name, damage := range map[string]func(network){
		"stale only":   func(s network) { s.queues[2] = s.queues[2][:1] },
		"wrong sender": func(s network) { s.queues[2][0][24]++ },
		"wrong port":   func(s network) { s.queues[2][0][26]++ },
		"better than sender": func(s network) {
			s.queues[2][0] = s.queues[2][1]
			be.PutUint32(s.queues[2][0][13:], 1)
		},
		"overflow":        func(s network) { be.PutUint32(s.queues[2][1][13:], math.MaxUint32) },
		"lost record":     func(s network) { s.nodes[1].ports[0].present = false },
		"retained sender": func(s network) { s.nodes[1].ports[0].best[24]++ },
		"shorter cost":    func(s network) { s.nodes[1].cost-- },
		"nonzero self":    func(s network) { s.nodes[0].cost++ },
		"unknown parent":  func(s network) { s.nodes[1].parent++ },
		"second parent":   func(s network) { s.nodes[1].roles[1] = rootPort },
	} {
		g, _, s := progressChain()
		damage(s)
		if err := g.checkProgress(s); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestProgressDelivery(t *testing.T) {
	g, before, after := progressChain()
	if err := g.checkDelivery(before, after, 0); err != nil {
		t.Fatal(err)
	}
	// A stale return message changes the root's retained record but
	// cannot change its label or cause another announcement.
	next := after.clone()
	next.nodes[0].ports = slices.Clone(after.nodes[0].ports)
	p := &next.nodes[0].ports[0]
	p.present, p.best = true, next.queues[1][0]
	next.queues[1] = nil
	if err := g.checkDelivery(after, next, 1); err != nil {
		t.Fatal(err)
	}
	next.queues[0] = []bpdu{progressFrame(next.nodes[0], 0)}
	if err := g.checkDelivery(after, next, 1); err == nil {
		t.Fatal("accepted a new send with no rank improvement")
	}
	for name, damage := range map[string]func(network){
		"another dequeue": func(s network) { s.queues[1] = nil },
		"same head":       func(s network) { s.queues[0] = before.queues[0] },
		"reorder":         func(s network) { slices.Reverse(s.queues[2]) },
		"extra send":      func(s network) { s.queues[2] = append(s.queues[2], s.queues[2][1]) },
		"other bridge":    func(s network) { s.nodes[2].roles[0] = blocked },
	} {
		_, _, next := progressChain()
		damage(next)
		if err := g.checkProgress(next); err != nil {
			t.Fatalf("%s should require transition history: %v", name, err)
		}
		if err := g.checkDelivery(before, next, 0); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}
