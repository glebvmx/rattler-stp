// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
)

// Cold start on point-to-point links. Drain reliable directional FIFOs at
// tick zero, then advance through two Forward Delays in bridge index order.
type rapidNetwork struct {
	nodes  []rapidBridge
	queues [][][36]byte
}

func (s rapidNetwork) clone() rapidNetwork {
	return rapidNetwork{slices.Clone(s.nodes), slices.Clone(s.queues)}
}

func (b rapidBridge) appendObserved(buf []byte) []byte {
	buf = b.appendState(buf)
	buf = append(buf, boolByte(b.started))
	buf = be.AppendUint64(buf, b.now)
	buf = be.AppendUint64(buf, b.root)
	buf = be.AppendUint32(buf, b.cost)
	buf = be.AppendUint16(buf, b.parent)
	buf = append(buf, b.roles...)
	for _, p := range b.gates {
		buf = append(buf, p.phase, boolByte(p.learn), boolByte(p.forward))
		buf = be.AppendUint64(buf, p.since)
		buf = be.AppendUint64(buf, p.due)
	}
	return buf
}

func (s rapidNetwork) key() string {
	var buf []byte
	for _, b := range s.nodes {
		buf = b.appendObserved(buf)
	}
	for _, q := range s.queues {
		buf = be.AppendUint64(buf, uint64(len(q)))
		for _, f := range q {
			buf = append(buf, f[:]...)
		}
	}
	return string(buf)
}

// A cable can carry user traffic only when both endpoints forward.
// Check each cable individually so a parallel pair can close a cycle.
func (s rapidNetwork) safe(g *topology) error {
	parent := make([]int, len(s.nodes))
	for i, b := range s.nodes {
		parent[i] = i
		if !b.started {
			continue
		}
		for j, p := range b.gates {
			role := b.roles[j]
			if role > 3 || p.phase < blocking || p.phase > forwarding ||
				p.learn != (p.phase >= learning) || p.forward != (p.phase == forwarding) ||
				((role == blocked || role == 3) != (p.phase == blocking)) {
				return fmt.Errorf("invalid role %d or gate %+v on %016x/%04x", role, p, b.id, b.ports[j].id)
			}
		}
	}
	find := func(i int) int {
		for parent[i] != i {
			i = parent[i]
		}
		return i
	}
	for ch := 0; ch < len(g.to); ch += 2 {
		x, y := g.to[ch], g.to[ch+1]
		a, b := s.nodes[x.node], s.nodes[y.node]
		if !a.started || !b.started || !a.gates[x.port].forward || !b.gates[y.port].forward {
			continue
		}
		u, v := find(x.node), find(y.node)
		if u == v {
			return fmt.Errorf("forwarding cycle through link %d", ch/2)
		}
		parent[u] = v
	}
	return nil
}

func (s rapidNetwork) apply(d *driver, g *topology, i int, e event) error {
	old := s.nodes[i]
	b, tx, err := d.rapidStep(old, e)
	if err != nil {
		return fmt.Errorf("bridge %016x at %d: %w", old.id, e.now, err)
	}
	// Replay each transition with its complete input. Compare every changed
	// bridge record and the ordered TX list before routing the frames.
	again, actions, err := d.rapidStep(old, e)
	if err != nil {
		return fmt.Errorf("replaying bridge %016x: %w", old.id, err)
	}
	if !slices.Equal(tx, actions) || !slices.Equal(b.appendObserved(nil), again.appendObserved(nil)) {
		return fmt.Errorf("replay diverged on bridge %016x", old.id)
	}
	if !b.started || b.now != e.now || len(b.roles) != len(old.ports) || len(b.gates) != len(old.ports) ||
		(e.kind == start && len(tx) != len(old.ports)) || (e.kind == advance && len(tx) != 0) {
		return fmt.Errorf("unexpected snapshot or transmission count on bridge %016x", old.id)
	}
	s.nodes[i] = b
	sent := make([]bool, len(b.ports))
	for _, a := range tx {
		p := slices.IndexFunc(b.ports, func(p port) bool { return p.id == a.port })
		f := a.data
		if p < 0 || sent[p] || be.Uint32(f[:]) != 0x00000202 || f[35] != 0 {
			return fmt.Errorf("unexpected RST BPDU on %016x/%04x", b.id, a.port)
		}
		sent[p] = true
		switch f[4] {
		case 0x0e: // Designated, Proposal
			if b.roles[p] != designated || b.gates[p].phase != listening ||
				be.Uint64(f[5:]) != b.root || be.Uint32(f[13:]) != b.cost ||
				be.Uint64(f[17:]) != b.id || be.Uint16(f[25:]) != a.port {
				return fmt.Errorf("invalid proposal on %016x/%04x", b.id, a.port)
			}
		case 0x44: // Alternate Agreement, both data controls off
			f[4] = 0x0e
			if e.kind != receive || e.ingress != a.port || b.roles[p] != blocked ||
				b.gates[p].learn || b.gates[p].forward || !slices.Equal(f[:], e.data) {
				return fmt.Errorf("invalid alternate agreement on %016x/%04x", b.id, a.port)
			}
		case 0x78: // Root, Agreement, Learning, Forwarding
			f[4] = 0x0e
			if e.kind != receive || e.ingress != a.port || b.roles[p] != rootPort ||
				!b.gates[p].forward || !slices.Equal(f[:], e.data) {
				return fmt.Errorf("invalid agreement on %016x/%04x", b.id, a.port)
			}
			for j, other := range b.gates {
				if j != p && (other.learn || other.forward) {
					return fmt.Errorf("agreement before synchronization on %016x/%04x", b.id, a.port)
				}
			}
		default:
			return fmt.Errorf("unexpected RST BPDU flags %02x", f[4])
		}
		ch := g.route[i][p]
		s.queues[ch] = append(slices.Clip(s.queues[ch]), a.data)
	}
	return s.safe(g)
}

func bootRapid(d *driver, g *topology) (rapidNetwork, error) {
	s := rapidNetwork{make([]rapidBridge, len(g.initial)), make([][][36]byte, len(g.to))}
	for i, b := range g.initial {
		s.nodes[i] = rapidBridge{bridge: b}
		if err := s.apply(d, g, i, event{kind: start}); err != nil {
			return s, err
		}
	}
	return s, nil
}

func (s rapidNetwork) deliver(d *driver, g *topology, ch int) error {
	x := g.to[ch]
	f := s.queues[ch][0]
	s.queues[ch] = s.queues[ch][1:]
	return s.apply(d, g, x.node, event{receive, 0, s.nodes[x.node].ports[x.port].id, f[:]})
}

// Before advancing any timers, require agreement on both ends of every
// tree link. A Designated endpoint opposite an Alternate may still wait.
func (s rapidNetwork) settled(g *topology, o oracle, early bool) error {
	snapshot := network{nodes: make([]bridge, len(s.nodes))}
	for i, b := range s.nodes {
		snapshot.nodes[i] = b.bridge
	}
	if early {
		if err := o.verify(g, snapshot); err != nil {
			return err
		}
		for i, p := range o.parent {
			if p >= 0 {
				x := g.to[g.route[i][p]]
				if !s.nodes[i].gates[p].forward || !s.nodes[x.node].gates[x.port].forward {
					return fmt.Errorf("tree link at node %d port %d needed a timer", i, p)
				}
			}
		}
		return nil
	}
	return o.verifyTree(g, snapshot, func(x endpoint) bool { return s.nodes[x.node].gates[x.port].forward })
}

func (s rapidNetwork) finish(d *driver, g *topology, o oracle) error {
	if err := s.settled(g, o, true); err != nil {
		return err
	}
	for _, tick := range []uint64{3840, 7680} {
		for i := range s.nodes {
			old := s.nodes[i]
			if err := s.apply(d, g, i, event{kind: advance, now: tick}); err != nil {
				return err
			}
			for p, gate := range old.gates {
				want := gate.phase
				if want == listening || want == learning {
					want++
				}
				if s.nodes[i].gates[p].phase != want {
					return fmt.Errorf("wrong phase at tick %d on %016x/%04x", tick, old.id, old.ports[p].id)
				}
			}
		}
	}
	return s.settled(g, o, false)
}

func rapidTrace(path []int) string {
	parts := make([]string, len(path))
	for i, ch := range path {
		parts[i] = strconv.Itoa(ch)
	}
	return strings.Join(parts, ",")
}

func rapidReplay(path []int, stall bool) string {
	trace := rapidTrace(path)
	if !stall {
		return trace
	}
	if trace == "" {
		return "stall"
	}
	return trace + ",stall"
}

// Withhold every remaining frame while advancing each bridge twice.
func (s rapidNetwork) stall(d *driver, g *topology) error {
	for _, tick := range []uint64{3840, 7680} {
		for j := range s.nodes {
			if err := s.apply(d, g, j, event{kind: advance, now: tick}); err != nil {
				return fmt.Errorf("stalled at tick %d on node %d: %w", tick, j, err)
			}
		}
	}
	return nil
}

func searchRapid(d *driver, f fixture, budget int) (stats, error) {
	var m stats
	if budget < 1 {
		return m, fmt.Errorf("state budget must be positive")
	}
	initial, err := bootRapid(d, f.g)
	if err != nil {
		return m, err
	}
	o := reference(f.g)
	type visit struct {
		state rapidNetwork
		path  []int
	}
	witness := func(path []int, err error) error {
		return fmt.Errorf("%w (replay with -mode rstp -case %s -replay %s)", err, f.name, rapidTrace(path))
	}
	vertices := []visit{{state: initial}}
	seen := map[string]bool{initial.key(): true}
	m.states = 1
	for i := 0; i < len(vertices); i++ {
		v := vertices[i]
		drained := true
		for ch, q := range v.state.queues {
			if len(q) == 0 {
				continue
			}
			drained = false
			m.transitions++
			child := v.state.clone()
			path := append(slices.Clip(v.path), ch)
			if err := child.deliver(d, f.g, ch); err != nil {
				return m, witness(path, err)
			}
			key := child.key()
			if seen[key] {
				continue
			}
			if len(vertices) >= budget {
				return m, witness(path, fmt.Errorf("incomplete RSTP search, state budget %d exhausted", budget))
			}
			seen[key] = true
			vertices = append(vertices, visit{child, path})
			m.states++
			m.maxDepth = max(m.maxDepth, len(path))
		}
		if !drained {
			// Freeze every FIFO prefix, including partially synchronized
			// triangles. These probes must not mutate the BFS frontier.
			if err := v.state.clone().stall(d, f.g); err != nil {
				return m, fmt.Errorf("%w (replay with -mode rstp -case %s -replay %s)", err, f.name, rapidReplay(v.path, true))
			}
		} else {
			m.terminals++
			if err := v.state.clone().finish(d, f.g, o); err != nil {
				return m, witness(v.path, err)
			}
		}
	}
	if m.terminals == 0 {
		return m, fmt.Errorf("no drained RSTP state")
	}
	return m, nil
}

func simulateRapid(d *driver, g *topology, prefix []int, r *rand.Rand, stall bool) (rapidNetwork, []int, error) {
	s, err := bootRapid(d, g)
	if err != nil {
		return s, nil, err
	}
	var path, choices []int
	for {
		choices = choices[:0]
		for ch, q := range s.queues {
			if len(q) > 0 {
				choices = append(choices, ch)
			}
		}
		n := len(path)
		if stall && n == len(prefix) {
			if len(choices) == 0 {
				return s, path, fmt.Errorf("stall after quiescence at step %d", n)
			}
			return s, path, s.stall(d, g)
		}
		if len(choices) == 0 {
			if n < len(prefix) {
				return s, path, fmt.Errorf("trace continues past quiescence at step %d", n)
			}
			return s, path, s.finish(d, g, reference(g))
		}
		if n == 100000 {
			return s, path, fmt.Errorf("delivery bound exhausted")
		}
		ch := choices[0]
		if n < len(prefix) {
			ch = prefix[n]
			if !slices.Contains(choices, ch) {
				return s, path, fmt.Errorf("channel %d unavailable at step %d, enabled %v", ch, n, choices)
			}
		} else if r != nil {
			ch = choices[r.IntN(len(choices))]
		}
		path = append(path, ch)
		if err := s.deliver(d, g, ch); err != nil {
			return s, path, fmt.Errorf("delivery %d on channel %d: %w", n, ch, err)
		}
	}
}

func runRapid(d *driver, name, replay string, budget, count int, seed uint64) error {
	if count < 0 || (count > 0 && uint64(count-1) > math.MaxUint64-seed) {
		return fmt.Errorf("invalid random seed range")
	}
	var prefix []int
	stall := false
	if replay != "" {
		if name == "" {
			return fmt.Errorf("-replay requires -case")
		}
		parts := strings.Split(replay, ",")
		if parts[len(parts)-1] == "stall" {
			stall = true
			parts = parts[:len(parts)-1]
		}
		for _, part := range parts {
			ch, err := strconv.Atoi(part)
			if err != nil || ch < 0 {
				return fmt.Errorf("invalid channel %q", part)
			}
			prefix = append(prefix, ch)
		}
	}
	for _, f := range examples() {
		if name != "" && name != f.name {
			continue
		}
		if name == "" && (f.name == "pair" || f.name == "parallel" || f.name == "triangle") {
			m, err := searchRapid(d, f, budget)
			if err != nil {
				return fmt.Errorf("%s: %w", f.name, err)
			}
			fmt.Printf("rstp %s states=%d transitions=%d terminals=%d max_depth=%d replay=ok\n", f.name, m.states, m.transitions, m.terminals, m.maxDepth)
		}
		end, path, err := simulateRapid(d, f.g, prefix, nil, stall)
		if err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
		fmt.Printf("rstp %s deliveries=%d replay=ok\n", f.name, len(path))
		if name != "" {
			for _, b := range end.nodes {
				fmt.Printf("bridge=%016x root=%016x cost=%d root_port=%04x\n", b.id, b.root, b.cost, b.parent)
				for i, p := range b.ports {
					role := [...]string{"alternate", "root", "designated", "backup"}[b.roles[i]]
					fmt.Printf("  port=%04x role=%s forward=%t\n", p.id, role, b.gates[i].forward)
				}
			}
			fmt.Printf("trace=%s\n", rapidReplay(path, stall))
			return nil
		}
	}
	if name != "" {
		return fmt.Errorf("unknown RSTP case %q", name)
	}
	total := 0
	for i := range count {
		k := seed + uint64(i)
		r := rand.New(rand.NewPCG(k, 7))
		_, path, err := simulateRapid(d, randomTopology(r), nil, r, false)
		if err != nil {
			return fmt.Errorf("replay with -mode rstp -random 1 -seed %d: %w", k, err)
		}
		total += len(path)
	}
	if count > 0 {
		fmt.Printf("rstp random cases=%d first_seed=%d deliveries=%d replay=ok\n", count, seed, total)
	}
	return nil
}
