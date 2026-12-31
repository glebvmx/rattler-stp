// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
)

// Observe between Hello waves. The two later checkpoints allow time for
// stale information to age out and both Forward Delays to pass after a cut.
const (
	liveInitial = 23*helloTicks + 128
	liveCut     = 50*helloTicks + 128
	liveRepair  = 80*helloTicks + 128
	liveHold    = 2*3840 + 2
)

type liveArrival struct {
	at, epoch uint64
	data      [36]byte
}

type liveNetwork struct {
	fixture
	nodes                  []liveBridge
	queues                 [][]liveArrival
	down                   []bool
	now                    uint64
	events, drops, flushes int

	// Only sampled runs use jitter, a seeded startup loss and random ties.
	r    *rand.Rand
	loss int
}

func liveObserved(buf []byte, b liveBridge) []byte {
	buf = b.rapidBridge.appendObserved(buf)
	buf = be.AppendUint64(buf, b.helloAt)
	buf = be.AppendUint64(buf, b.deadline)
	for _, c := range b.clocks {
		buf = be.AppendUint64(buf, c.expires)
		buf = be.AppendUint64(buf, c.epoch)
		buf = be.AppendUint64(buf, c.tcUntil)
		buf = append(buf, boolByte(c.flush))
	}
	return buf
}

// The search has fixed links, unit latency, no loss and no random choices.
// Include the captured receiving epoch as well as every byte still in flight.
func (s liveNetwork) key() string {
	buf := be.AppendUint64(nil, s.now)
	for _, b := range s.nodes {
		buf = liveObserved(buf, b)
	}
	for _, q := range s.queues {
		buf = be.AppendUint64(buf, uint64(len(q)))
		for _, a := range q {
			buf = be.AppendUint64(buf, a.at)
			buf = be.AppendUint64(buf, a.epoch)
			buf = append(buf, a.data[:]...)
		}
	}
	return string(buf)
}

// Check the physical forwarding graph after every transition, including
// individual endpoint changes. Parallel cables count as separate edges.
func (s liveNetwork) safe() error {
	parent := make([]int, len(s.nodes))
	for i := range parent {
		parent[i] = i
	}
	find := func(i int) int {
		for parent[i] != i {
			i = parent[i]
		}
		return i
	}
	open := func(x endpoint) bool {
		b := s.nodes[x.node]
		return b.started && b.gates[x.port].forward
	}
	for link, down := range s.down {
		x, y := s.g.to[2*link], s.g.to[2*link+1]
		if down || !open(x) || !open(y) {
			continue
		}
		a, b := find(x.node), find(y.node)
		if a == b {
			return fmt.Errorf("forwarding cycle through link %d at tick %d after event %d", link, s.now, s.events)
		}
		parent[a] = b
	}
	return nil
}

// The parser checks each snapshot. Also check the periodic clock and
// link generations across transitions, including on all untouched ports.
func checkLiveClock(old, b liveBridge, e event) error {
	want := old.helloAt
	if e.kind == start || e.now == want {
		if e.now > math.MaxUint64-helloTicks {
			return errors.New("Hello clock overflow")
		}
		want = e.now + helloTicks
	}
	if b.helloAt != want {
		return fmt.Errorf("next Hello at %d, want %d", b.helloAt, want)
	}
	for p, c := range b.clocks {
		var epoch uint64
		if old.started {
			epoch = old.clocks[p].epoch
		}
		if (e.kind == disable || e.kind == enable) && b.ports[p].id == e.ingress {
			epoch++
		}
		if c.epoch != epoch || c.expires != 0 && (c.expires <= e.now || c.expires-e.now > 3*helloTicks) ||
			c.tcUntil != 0 && (c.tcUntil <= e.now || c.tcUntil-e.now > 2*helloTicks) {
			return fmt.Errorf("unexpected port clock %+v on %04x at %d", c, b.ports[p].id, e.now)
		}
	}
	return nil
}

func (s *liveNetwork) apply(d *driver, i int, e event, epoch uint64) ([]rapidAction, error) {
	old := s.nodes[i]
	b, tx, err := differentialStep(d, old, e, epoch)
	if err != nil {
		return nil, fmt.Errorf("bridge %016x at %d event %d port %04x: %w", old.id, e.now, e.kind, e.ingress, err)
	}
	again, actions, err := d.liveStep(old, e, epoch)
	if err != nil {
		return nil, fmt.Errorf("replaying bridge %016x: %w", old.id, err)
	}
	if !slices.Equal(tx, actions) || !slices.Equal(liveObserved(nil, b), liveObserved(nil, again)) {
		return nil, fmt.Errorf("replay diverged on %016x at %d", old.id, e.now)
	}
	if err := checkLiveClock(old, b, e); err != nil {
		return nil, fmt.Errorf("bridge %016x: %w", old.id, err)
	}
	if e.kind == start && len(tx) != len(b.ports) {
		return nil, fmt.Errorf("incomplete startup on %016x", old.id)
	}
	for _, c := range b.clocks {
		if c.flush {
			s.flushes++
		}
	}
	s.events++
	s.nodes[i] = b
	return tx, s.safe()
}

// Arrival order is FIFO in each direction, including when jitter would
// otherwise overtake an earlier frame. Appends cannot mutate a BFS sibling.
func (s *liveNetwork) send(i int, tx []rapidAction) error {
	b := s.nodes[i]
	for _, a := range tx {
		p := slices.IndexFunc(b.ports, func(p port) bool { return p.id == a.port })
		if p < 0 || b.gates[p].phase == disabled || !liveProfile(a.data[:]) {
			return fmt.Errorf("unexpected RST BPDU on %016x/%04x", b.id, a.port)
		}
		ch := s.g.route[i][p]
		if s.down[ch/2] {
			return fmt.Errorf("transmission on cut link %d", ch/2)
		}
		if (s.name == "lost-hellos" && ch == 0 && s.now >= liveInitial && s.now < liveInitial+4*helloTicks) ||
			(s.r != nil && s.now == 0 && ch == s.loss) {
			s.drops++
			continue
		}
		at := s.now + 1
		if s.r != nil {
			at += uint64(s.r.IntN(5))
		}
		if s.name == "delayed" {
			at = max(at, liveHold)
		}
		q := s.queues[ch]
		if len(q) > 0 {
			at = max(at, q[len(q)-1].at)
		}
		x := s.g.to[ch]
		epoch := s.nodes[x.node].clocks[x.port].epoch
		s.queues[ch] = append(slices.Clip(q), liveArrival{at, epoch, a.data})
	}
	return nil
}

func bootLive(d *driver, f fixture, r *rand.Rand) (liveNetwork, error) {
	s := liveNetwork{fixture: f, nodes: make([]liveBridge, len(f.g.initial)),
		queues: make([][]liveArrival, len(f.g.to)), down: make([]bool, len(f.g.to)/2), r: r}
	if r != nil {
		s.loss = r.IntN(len(s.queues))
	}
	// Install all receiving clocks before capturing epochs for the first wave.
	pending := make([][]rapidAction, len(s.nodes))
	for i, b := range f.g.initial {
		s.nodes[i].bridge = b
		tx, err := s.apply(d, i, event{kind: start}, 0)
		if err != nil {
			return s, err
		}
		pending[i] = tx
	}
	for i, tx := range pending {
		if err := s.send(i, tx); err != nil {
			return s, err
		}
	}
	return s, nil
}

// Drain timers in node order before any same-tick network input. Only
// simultaneous heads on different directed FIFOs introduce a choice.
func (s liveNetwork) choices(limit uint64) []scheduled {
	var out []scheduled
	for i, b := range s.nodes {
		if b.deadline != 0 && b.deadline <= limit && (len(out) == 0 || b.deadline < limit) {
			limit = b.deadline
			out = []scheduled{{limit, advance, i}}
		}
	}
	for ch, q := range s.queues {
		if len(q) == 0 || q[0].at > limit {
			continue
		}
		if q[0].at < limit {
			limit, out = q[0].at, out[:0]
		}
		if len(out) == 0 || out[0].kind == receive {
			out = append(out, scheduled{limit, receive, ch})
		}
	}
	return out
}

func (s *liveNetwork) fire(d *driver, next scheduled) error {
	if next.at < s.now || s.events >= 100000 {
		return fmt.Errorf("time regression or event limit at %s", next)
	}
	s.now = next.at
	i := next.index
	e := event{kind: next.kind, now: s.now}
	var epoch uint64
	if next.kind == receive {
		ch := next.index
		x := s.g.to[ch]
		i = x.node
		a := s.queues[ch][0]
		s.queues[ch] = s.queues[ch][1:]
		if s.down[ch/2] || a.epoch != s.nodes[i].clocks[x.port].epoch {
			return fmt.Errorf("undiscarded frame at %s", next)
		}
		e.ingress, e.data, epoch = s.nodes[i].ports[x.port].id, a.data[:], a.epoch
	}
	tx, err := s.apply(d, i, e, epoch)
	if err != nil {
		return err
	}
	return s.send(i, tx)
}

// A physical link change drops both in-flight queues. Process both endpoint
// events before admitting the new advertisements to the new link incarnation.
func (s *liveNetwork) link(d *driver, link int, down bool) error {
	s.down[link] = down
	ch := 2 * link
	s.queues[ch], s.queues[ch+1] = nil, nil
	kind := enable
	if down {
		kind = disable
	}
	ends := s.g.to[ch : ch+2]
	var pending [2][]rapidAction
	for j, x := range ends {
		b := s.nodes[x.node]
		e := event{kind, s.now, b.ports[x.port].id, nil}
		tx, err := s.apply(d, x.node, e, 0)
		if err != nil {
			return err
		}
		after := s.nodes[x.node]
		g := after.gates[x.port]
		if (g.phase == disabled) != down || g.learn || g.forward || after.clocks[x.port].expires != 0 ||
			after.ports[x.port].present {
			return fmt.Errorf("link %d retained information at %d", link, s.now)
		}
		pending[j] = tx
	}
	for j, x := range ends {
		if err := s.send(x.node, pending[j]); err != nil {
			return err
		}
	}
	return nil
}

func (s *liveNetwork) until(d *driver, limit uint64) error {
	if limit < s.now {
		return fmt.Errorf("tick %d already passed", limit)
	}
	for {
		opts := s.choices(limit)
		if len(opts) == 0 {
			s.now = limit
			return nil
		}
		pick := 0
		if s.r != nil && len(opts) > 1 {
			pick = s.r.IntN(len(opts))
		}
		if err := s.fire(d, opts[pick]); err != nil {
			return fmt.Errorf("%s: %w", opts[pick], err)
		}
	}
}

func (s liveNetwork) settled() error {
	for ch, q := range s.queues {
		if len(q) != 0 {
			return fmt.Errorf("channel %d still busy", ch)
		}
	}
	snapshot := timedNetwork{nodes: make([]timedBridge, len(s.nodes))}
	for i, b := range s.nodes {
		snapshot.nodes[i] = timedBridge{bridge: b.bridge, gates: b.gates}
	}
	return checkForest(snapshot, s.g, s.down)
}

// Exhaust only a fault-free pair through two Hello waves. The horizon
// falls well before a timer-only transition could start forwarding.
func searchLive(d *driver, f fixture, budget int) (stats, error) {
	var m stats
	if budget < 1 {
		return m, fmt.Errorf("state budget must be positive")
	}
	initial, err := bootLive(d, f, nil)
	if err != nil {
		return m, err
	}
	type visit struct {
		s    liveNetwork
		path []scheduled
	}
	work := []visit{{s: initial}}
	seen := map[string]bool{initial.key(): true}
	m.states = 1
	for i := 0; i < len(work); i++ {
		v := work[i]
		opts := v.s.choices(searchUntil)
		if len(opts) == 0 {
			m.terminals++
			if err := v.s.settled(); err != nil {
				return m, fmt.Errorf("at horizon %d after %s: %w", searchUntil, traceText(v.path), err)
			}
		}
		for _, next := range opts {
			m.transitions++
			child := v.s
			child.nodes, child.queues = slices.Clone(child.nodes), slices.Clone(child.queues)
			path := append(slices.Clip(v.path), next)
			if err := child.fire(d, next); err != nil {
				return m, fmt.Errorf("after %s: %w", traceText(path), err)
			}
			key := child.key()
			if seen[key] {
				continue
			}
			if m.states >= budget {
				return m, fmt.Errorf("incomplete timed RSTP search, budget %d exhausted at %s", budget, traceText(path))
			}
			seen[key] = true
			work = append(work, visit{child, path})
			m.states++
			m.maxDepth = max(m.maxDepth, len(path))
		}
	}
	if m.terminals == 0 {
		return m, fmt.Errorf("no timed RSTP horizon state")
	}
	return m, nil
}

func (s *liveNetwork) checkpoint(d *driver, tick uint64) error {
	if err := s.until(d, tick); err != nil {
		return err
	}
	if err := s.settled(); err != nil {
		return fmt.Errorf("forest at tick %d: %w", tick, err)
	}
	return nil
}

// A unidirectional blackout on a pair starts between Hello waves. The
// child must forget the old vector and close exactly three Hellos after
// the last delivery, even though it continues sending in reverse.
func (s *liveNetwork) lostHellos(d *driver) error {
	const expires = 23*helloTicks + 1 + 3*helloTicks
	if err := s.until(d, expires-1); err != nil {
		return err
	}
	b := s.nodes[1]
	if !b.gates[0].forward || b.root != s.nodes[0].id || b.clocks[0].expires != expires {
		return fmt.Errorf("preferred root not retained up to tick %d", expires-1)
	}
	if err := s.until(d, expires); err != nil {
		return err
	}
	b = s.nodes[1]
	if s.drops < 3 || b.root != b.id || b.parent != 0 || b.ports[0].present ||
		b.clocks[0].expires != 0 || b.gates[0].phase != blocking || !b.clocks[0].flush {
		return fmt.Errorf("missing expiry, block or flush at tick %d", expires)
	}
	return s.checkpoint(d, liveCut)
}

func (s *liveNetwork) exercise(d *driver) error {
	if s.name == "delayed" {
		if err := s.until(d, liveHold-1); err != nil {
			return err
		}
		for _, b := range s.nodes {
			for p, g := range b.gates {
				if g.phase != blocking || b.clocks[p].expires != 0 {
					return fmt.Errorf("opened before first BPDU on %016x/%04x", b.id, b.ports[p].id)
				}
			}
		}
		return s.checkpoint(d, liveCut)
	}
	if err := s.checkpoint(d, liveInitial); err != nil {
		return err
	}
	var links []int
	switch s.name {
	case "lost-hellos":
		return s.lostHellos(d)
	case "single-link":
		links = []int{0}
	case "root-loss":
		links = []int{0, 2} // Isolate bridge zero in the triangle.
	case "random":
		links = []int{s.r.IntN(len(s.down))}
	default:
		return nil
	}
	// Cut just after a periodic wave was queued, before its delivery.
	if err := s.until(d, 24*helloTicks); err != nil {
		return err
	}
	for _, link := range links {
		if err := s.link(d, link, true); err != nil {
			return err
		}
	}
	if err := s.checkpoint(d, liveCut); err != nil {
		return err
	}
	for _, link := range links {
		if err := s.link(d, link, false); err != nil {
			return err
		}
	}
	return s.checkpoint(d, liveRepair)
}

func randomLive(r *rand.Rand) fixture {
	n := 2 + r.IntN(4)
	g := newTopology(n)
	r.Shuffle(n, func(i, j int) {
		g.initial[i], g.initial[j] = g.initial[j], g.initial[i]
	})
	// Two nodes produce two parallel cables. A single cut always leaves
	// a connected path. Assign each direction its own receiving cost.
	for i := range n {
		g.connect(i, (i+1)%n, uint16(1+r.IntN(8)), uint16(1+r.IntN(8)))
	}
	return fixture{"random", g}
}

func runLive(d *driver, name string, budget, count int, seed uint64) error {
	if count < 0 || count > 0 && uint64(count-1) > math.MaxUint64-seed {
		return fmt.Errorf("invalid random seed range")
	}
	fs := examples()
	pair, triangle := fs[0].g, fs[2].g
	fs = append(fs, fixture{"single-link", triangle}, fixture{"root-loss", triangle},
		fixture{"delayed", triangle}, fixture{"lost-hellos", pair})
	for _, f := range fs {
		if name != "" && name != f.name {
			continue
		}
		if f.name == "pair" {
			m, err := searchLive(d, f, budget)
			if err != nil {
				return fmt.Errorf("pair: %w", err)
			}
			fmt.Printf("rstp-timed pair horizon=%d states=%d transitions=%d terminals=%d max_depth=%d replay=ok\n",
				searchUntil, m.states, m.transitions, m.terminals, m.maxDepth)
		}
		s, err := bootLive(d, f, nil)
		if err == nil {
			err = s.exercise(d)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
		fmt.Printf("rstp-timed %s until=%d events=%d drops=%d flushes=%d replay=ok\n",
			f.name, s.now, s.events, s.drops, s.flushes)
		if name != "" {
			return nil
		}
	}
	if name != "" {
		return fmt.Errorf("unknown timed RSTP case %q", name)
	}
	total := 0
	for i := range count {
		k := seed + uint64(i)
		r := rand.New(rand.NewPCG(k, 8))
		s, err := bootLive(d, randomLive(r), r)
		if err == nil {
			err = s.exercise(d)
		}
		if err != nil {
			return fmt.Errorf("replay with -mode rstp-timed -random 1 -seed %d: %w", k, err)
		}
		total += s.events
	}
	if count > 0 {
		fmt.Printf("rstp-timed random cases=%d first_seed=%d events=%d replay=ok\n", count, seed, total)
	}
	return nil
}
