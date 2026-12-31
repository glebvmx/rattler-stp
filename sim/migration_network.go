// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
)

// Node zero is a fixed, forwarding Configuration BPDU source. Both other
// nodes run the migration driver. They exchange their actual RST BPDUs.
type mixedChain struct {
	liveNetwork
	modes       [3][]portMode
	legacy      endpoint
	first, last uint64
	received    [3]int
}

func mixedTopology(r *rand.Rand) *topology {
	g := newTopology(3)
	base := uint64(0x8000020000000000) | uint64(r.Uint32())<<4
	for i := range g.initial {
		g.initial[i].id = base + uint64(i+1)
	}
	if r.IntN(2) != 0 {
		g.initial[1], g.initial[2] = g.initial[2], g.initial[1]
	}
	// Vary which port on the middle bridge faces the classic root.
	for _, i := range r.Perm(2) {
		g.connect(i, i+1, uint16(1+r.IntN(65535)), uint16(1+r.IntN(65535)))
	}
	for _, b := range g.initial {
		for p := range b.ports {
			// Both profiles accept these sorted, nonzero 8-bit port numbers.
			b.ports[p].id = uint16(0x8001 + 128*p + r.IntN(127))
		}
	}
	return g
}

func mixedConfig(root bridge) bpdu {
	var f bpdu
	be.PutUint64(f[5:], root.id)
	be.PutUint64(f[17:], root.id)
	be.PutUint16(f[25:], root.ports[0].id)
	be.PutUint16(f[29:], maxAgeTicks)
	be.PutUint16(f[31:], helloTicks)
	be.PutUint16(f[33:], 3840)
	return f
}

// A refresh extends migration hold-down. It must neither restart the two
// Forward Delays nor allow a downstream agreement to bypass them.
func (s *mixedChain) observe(i int, b mixedBridge) error {
	for p, m := range b.modes {
		id := b.ports[p].id
		if (endpoint{i, p}) != s.legacy || s.last == 0 {
			if m != (portMode{proposed: m.proposed}) {
				return fmt.Errorf("unexpected mode %+v on %016x/%04x", m, b.id, id)
			}
			continue
		}
		if m != (portMode{classic: true, until: s.last + 768}) ||
			!b.ports[p].present || b.ports[p].best[4] != 12 || b.roles[p] != rootPort {
			return fmt.Errorf("classic root information changed on %016x/%04x at %d", b.id, id, b.now)
		}
		phase, due := byte(listening), s.first+3840
		if b.now >= s.first+7680 {
			phase, due = forwarding, 0
		} else if b.now >= s.first+3840 {
			phase, due = learning, s.first+7680
		}
		if g := b.gates[p]; g.phase != phase || g.due != due {
			return fmt.Errorf("classic gate on %016x/%04x at %d is %+v, want phase %d due %d", b.id, id, b.now, g, phase, due)
		}
	}
	return nil
}

func (s *mixedChain) step(d *driver, i int, e event, epoch uint64) ([]mixedAction, error) {
	old := mixedBridge{liveBridge: s.nodes[i], modes: s.modes[i]}
	b, tx, err := differentialMixed(d, old, e, epoch)
	if err != nil {
		return nil, fmt.Errorf("bridge %016x port %04x tick %d: %w", old.id, e.ingress, e.now, err)
	}
	again, actions, err := d.mixedStep(old, e, epoch)
	if err != nil {
		return nil, fmt.Errorf("replay on %016x: %w", old.id, err)
	}
	if !reflect.DeepEqual(b, again) || !reflect.DeepEqual(tx, actions) {
		return nil, fmt.Errorf("migration replay diverged on %016x at %d", b.id, e.now)
	}
	if err := s.observe(i, b); err != nil {
		return nil, err
	}
	s.nodes[i], s.modes[i] = b.liveBridge, b.modes
	s.events++
	return tx, nil
}

func (s *mixedChain) route(i int, tx []mixedAction) error {
	b := s.nodes[i]
	for _, a := range tx {
		p := slices.IndexFunc(b.ports, func(p port) bool { return p.id == a.port })
		if p < 0 {
			return fmt.Errorf("unknown TX port %04x on %016x", a.port, b.id)
		}
		if (endpoint{i, p}) == s.legacy {
			// The scripted root ignores the initial rapid advertisements.
			if s.last != 0 && (len(a.data) != frameLen || be.Uint32(a.data) != 0) {
				return fmt.Errorf("non-classic TX on migrated port %04x", a.port)
			}
			continue
		}
		if !liveProfile(a.data) {
			return fmt.Errorf("invalid rapid TX on %016x/%04x", b.id, a.port)
		}
		wire := rapidAction{port: a.port, data: [36]byte(a.data)}
		if err := s.send(i, []rapidAction{wire}); err != nil {
			return err
		}
	}
	return nil
}

func simulateMixed(d *driver, r *rand.Rand) (int, error) {
	g := mixedTopology(r)
	ch := g.route[0][0]
	s := mixedChain{
		liveNetwork: liveNetwork{fixture: fixture{"migration", g}, nodes: make([]liveBridge, 3),
			down: make([]bool, 2), queues: make([][]liveArrival, len(g.to))},
		legacy: g.to[ch], first: 1 + uint64(r.IntN(192)),
	}
	root := g.initial[0]
	root.root, root.roles = root.id, []byte{designated}
	s.nodes[0].rapidBridge = rapidBridge{bridge: root, started: true,
		gates: []portGate{{phase: forwarding, learn: true, forward: true}}}

	// Start both receiving clocks before stamping the first rapid frames.
	var pending [3][]mixedAction
	for i := 1; i <= 2; i++ {
		s.nodes[i].bridge = g.initial[i]
		s.modes[i] = make([]portMode, len(g.initial[i].ports))
		tx, err := s.step(d, i, event{kind: start}, 0)
		if err != nil {
			return s.events, err
		}
		pending[i] = tx
	}
	for i := 1; i <= 2; i++ {
		if err := s.route(i, pending[i]); err != nil {
			return s.events, err
		}
	}

	// The classic FIFO marks receive times for the fixed 35-byte frame.
	// Other FIFOs carry 36-byte RST BPDUs with unit link latency.
	const horizon = 17*helloTicks + 256
	config := mixedConfig(root)
	for t := s.first; t <= horizon; t += helloTicks {
		s.queues[ch] = append(s.queues[ch], liveArrival{at: t})
	}
	for {
		choices := s.choices(horizon)
		if len(choices) == 0 {
			break
		}
		next := choices[r.IntN(len(choices))]
		if next.at < s.now || s.events >= 10000 {
			return s.events, fmt.Errorf("time regression or event limit at %s", next)
		}
		s.now = next.at
		e := event{kind: next.kind, now: s.now}
		i := next.index
		var epoch uint64
		if e.kind == receive {
			x := g.to[next.index]
			i = x.node
			q := s.queues[next.index]
			s.queues[next.index] = q[1:]
			e.ingress = s.nodes[i].ports[x.port].id
			if next.index == ch {
				// This scripted source injects directly at the receiving port.
				epoch = s.nodes[i].clocks[x.port].epoch
				e.data, s.last = config[:], s.now
			} else {
				e.data, epoch = q[0].data[:], q[0].epoch
				s.received[i]++
			}
		}
		tx, err := s.step(d, i, e, epoch)
		if err != nil {
			return s.events, err
		}
		if err := s.route(i, tx); err != nil {
			return s.events, err
		}
	}
	if s.received[1] == 0 || s.received[2] == 0 || s.last != s.first+17*helloTicks {
		return s.events, fmt.Errorf("missing classic refresh or bidirectional rapid traffic")
	}
	return s.events, s.settled()
}

func runMixed(d *driver, count int, seed uint64) error {
	if count < 0 || count > 0 && uint64(count-1) > math.MaxUint64-seed {
		return fmt.Errorf("invalid random seed range")
	}
	total := 0
	for i := range count {
		k := seed + uint64(i)
		n, err := simulateMixed(d, rand.New(rand.NewPCG(k, 9)))
		if err != nil {
			return fmt.Errorf("replay with -mode migration -random 1 -seed %d: %w", k, err)
		}
		total += n
	}
	if count > 0 {
		fmt.Printf("migration random cases=%d first_seed=%d events=%d replay=ok\n", count, seed, total)
	}
	return nil
}
