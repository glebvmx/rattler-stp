// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"math/rand/v2"
	"slices"
)

type endpoint struct {
	node, port int
}

// Consecutive pairs of channels are the two directions of a physical link.
// route maps each local port to its outgoing channel.
type topology struct {
	initial []bridge
	route   [][]int
	to      []endpoint
}

func newTopology(n int) *topology {
	g := &topology{initial: make([]bridge, n), route: make([][]int, n)}
	for i := range g.initial {
		g.initial[i].id = 0x8000020000000000 + uint64(i+1)
	}
	return g
}

func (g *topology) connect(a, b int, costA, costB uint16) {
	add := func(i, ch int, cost uint16) endpoint {
		v := &g.initial[i]
		p := len(v.ports)
		v.ports = append(v.ports, port{id: 0x8001 + uint16(p), cost: cost})
		g.route[i] = append(g.route[i], ch)
		return endpoint{i, p}
	}
	ch := len(g.to)
	x := add(a, ch, costA)
	y := add(b, ch+1, costB)
	g.to = append(g.to, y, x)
}

type fixture struct {
	name string
	g    *topology
}

func examples() []fixture {
	pair := newTopology(2)
	pair.connect(0, 1, 7, 3)

	parallel := newTopology(2)
	parallel.connect(0, 1, 4, 4)
	parallel.connect(0, 1, 4, 4)
	// Cross the cables at bridge 1. The lower sender port must win even
	// though it connects to the higher local port.
	parallel.route[1][0], parallel.route[1][1] = 3, 1
	parallel.to[0].port, parallel.to[2].port = 1, 0

	triangle := newTopology(3)
	triangle.connect(0, 1, 4, 4)
	triangle.connect(1, 2, 4, 4)
	triangle.connect(2, 0, 4, 4)

	ring := newTopology(6)
	for i := range ring.initial {
		ring.connect(i, (i+1)%6, 1, 1)
	}

	diamond := newTopology(4)
	diamond.connect(0, 1, 2, 2)
	diamond.connect(0, 2, 3, 3)
	diamond.connect(2, 3, 9, 4)
	diamond.connect(1, 3, 4, 5) // Same total, lower sender ID on higher local port.

	redundant := newTopology(3)
	redundant.connect(0, 1, 4, 8)
	redundant.connect(0, 1, 9, 2)
	redundant.connect(1, 2, 4, 1)
	redundant.connect(1, 2, 3, 1)
	redundant.connect(2, 0, 6, 1)

	return []fixture{
		{"pair", pair},
		{"parallel", parallel},
		{"triangle", triangle},
		{"ring", ring},
		{"diamond", diamond},
		{"redundant", redundant},
		{"isolated", newTopology(1)},
	}
}

func randomTopology(r *rand.Rand) *topology {
	n := 2 + r.IntN(31)
	g := newTopology(n)
	r.Shuffle(n, func(i, j int) {
		g.initial[i], g.initial[j] = g.initial[j], g.initial[i]
	})
	// The spanning tree guarantees connectivity. Extra edges may be
	// parallel. Small integer costs deliberately produce equal paths.
	link := func(a, b int) {
		g.connect(a, b, uint16(1+r.IntN(8)), uint16(1+r.IntN(8)))
	}
	for i := 1; i < n; i++ {
		link(i, r.IntN(i))
	}
	extra := r.IntN(n + 1)
	for range extra {
		a := r.IntN(n)
		link(a, (a+1+r.IntN(n-1))%n)
	}
	return g
}

type network struct {
	nodes  []bridge
	queues [][]bpdu
}

// Bridge records and queued frames in older states stay immutable. This
// makes it safe for the search to branch at any pending channel head.
func (s network) clone() network {
	return network{slices.Clone(s.nodes), slices.Clone(s.queues)}
}

func (s network) enabled() []int {
	var choices []int
	for i, q := range s.queues {
		if len(q) != 0 {
			choices = append(choices, i)
		}
	}
	return choices
}

func (g *topology) boot(d *driver) (network, error) {
	s := network{slices.Clone(g.initial), make([][]bpdu, len(g.to))}
	for i := range s.nodes {
		if err := g.apply(d, s, i, event{kind: start}); err != nil {
			return network{}, err
		}
		if b := s.nodes[i]; b.root != b.id || b.cost != 0 || b.parent != 0 {
			return network{}, fmt.Errorf("bridge %d did not boot as root", i)
		}
	}
	for ch, q := range s.queues {
		if len(q) != 1 || advertised(q[0]) != labelOf(s.nodes[g.to[ch^1].node]) {
			return network{}, fmt.Errorf("channel %d missing its initial offer", ch)
		}
	}
	return s, g.checkProgress(s)
}

func (g *topology) apply(d *driver, s network, i int, e event) error {
	old := s.nodes[i]
	b, tx, err := d.step(old, e)
	if err != nil {
		return fmt.Errorf("bridge %016x port %04x: %w", old.id, e.ingress, err)
	}
	if e.kind != start && (b.root > old.root || b.root == old.root && b.cost > old.cost) {
		return fmt.Errorf("root or cost regressed on bridge %016x", old.id)
	}
	send := e.kind == start || b.root != old.root || b.cost != old.cost
	for p, role := range b.roles {
		if role > designated {
			return fmt.Errorf("unknown role %d on bridge %016x", role, b.id)
		}
		if !send || role != designated {
			continue
		}
		id := b.ports[p].id
		if len(tx) == 0 || tx[0].port != id {
			return fmt.Errorf("missing or out-of-order transmission on %016x/%04x", b.id, id)
		}
		data := tx[0].data
		if be.Uint64(data[5:]) != b.root || be.Uint32(data[13:]) != b.cost ||
			be.Uint64(data[17:]) != b.id || be.Uint16(data[25:]) != id {
			return fmt.Errorf("inconsistent advertisement on %016x/%04x", b.id, id)
		}
		ch := g.route[i][p]
		s.queues[ch] = append(slices.Clone(s.queues[ch]), data)
		tx = tx[1:]
	}
	if len(tx) != 0 {
		return fmt.Errorf("extra transmission on %016x/%04x", b.id, tx[0].port)
	}
	s.nodes[i] = b
	return nil
}

type delivery struct {
	ch   int
	data bpdu
}

func (g *topology) deliver(d *driver, s network, ch int, now uint64) (delivery, error) {
	before := s.clone()
	x := g.to[ch]
	f := s.queues[ch][0]
	s.queues[ch] = s.queues[ch][1:]
	e := event{receive, now, s.nodes[x.node].ports[x.port].id, f[:]}
	if err := g.apply(d, s, x.node, e); err != nil {
		return delivery{ch, f}, err
	}
	if err := g.checkDelivery(before, s, ch); err != nil {
		return delivery{ch, f}, err
	}
	return delivery{ch, f}, d.auditDelivery(before, s, x.node)
}
