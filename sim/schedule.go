// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// All simulation clocks use BPDU units (1/256 s). One channel traversal
// takes one tick. The relay's age increment accounts for this hop.
const (
	helloTicks   = 512
	holdTicks    = 256
	maxAgeTicks  = 5120
	searchUntil  = 2*helloTicks + 128
	silenceFrom  = 3 * helloTicks
	silenceUntil = 14 * helloTicks
	runUntil     = 15*helloTicks + 128
)

type arrival struct {
	at   uint64
	data bpdu
}

type scheduled struct {
	at    uint64
	kind  byte
	index int // bridge for Advance, directed channel's receiving endpoint otherwise
}

func (e scheduled) String() string {
	code := 'c'
	switch e.kind {
	case advance:
		code = 't'
	case disable:
		code = 'd'
	case enable:
		code = 'u'
	}
	return fmt.Sprintf("%d@%c%d", e.at, code, e.index)
}

func traceText(path []scheduled) string {
	items := make([]string, len(path))
	for i, e := range path {
		items[i] = e.String()
	}
	return strings.Join(items, ",")
}

type timedNetwork struct {
	now    uint64
	nodes  []timedBridge
	queues [][]arrival
	admin  []scheduled // remaining fixed link changes, immutable
}

// States and queued frames are immutable. fire replaces the affected bridge
// and queue slices, so branches can share their unchanged entries.
func (s timedNetwork) clone() timedNetwork {
	return timedNetwork{s.now, slices.Clone(s.nodes), slices.Clone(s.queues), s.admin}
}

// Use only the deadlines returned by Rattler. Process all timers at a tick
// in bridge index order before exploring any simultaneous FIFO deliveries.
func (s timedNetwork) choices(limit uint64) []scheduled {
	var out []scheduled
	for i, b := range s.nodes {
		if b.due != 0 && b.due <= limit && (len(out) == 0 || b.due < limit) {
			limit = b.due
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
	// At the same tick first drain timers and FIFO arrivals, then apply
	// each endpoint change in the order specified by the scenario.
	if len(s.admin) != 0 && (s.admin[0].at < limit || s.admin[0].at == limit && len(out) == 0) {
		return s.admin[:1]
	}
	return out
}

func timedFixtures() []fixture {
	fs := examples()
	return append(fs, fixture{"root-timeout", fs[0].g}, fixture{"backup", fs[1].g})
}

func silence(f fixture) bool {
	return f.name == "root-timeout" || f.name == "backup"
}

func (mode timedMode) boot(d *driver, f fixture) (timedNetwork, error) {
	s := timedNetwork{nodes: make([]timedBridge, len(f.g.initial)), queues: make([][]arrival, len(f.g.to))}
	if mode == changes && cut(f) {
		s.admin = []scheduled{{linkDown, disable, 0}, {linkDown, disable, 1},
			{linkUp, enable, 0}, {linkUp, enable, 1}}
	}
	for i, b := range f.g.initial {
		s.nodes[i] = mode.init(b)
		if _, err := s.apply(d, f, i, event{kind: start}); err != nil {
			return timedNetwork{}, err
		}
	}
	return s, nil
}

func (s *timedNetwork) fire(d *driver, f fixture, choice scheduled) ([]action, error) {
	if choice.at < s.now {
		return nil, fmt.Errorf("time regressed at %s", choice)
	}
	s.now = choice.at
	if choice.kind == advance {
		return s.apply(d, f, choice.index, event{kind: advance, now: s.now})
	}
	ch := choice.index
	x := f.g.to[ch]
	id := s.nodes[x.node].ports[x.port].id
	if choice.kind != receive {
		s.admin = s.admin[1:]
		return s.apply(d, f, x.node, event{choice.kind, s.now, id, nil})
	}
	return s.apply(d, f, x.node, s.receiveEvent(ch, id))
}

func (s *timedNetwork) receiveEvent(ch int, id uint16) event {
	packet := s.queues[ch][0]
	s.queues[ch] = s.queues[ch][1:]
	data := packet.data[:]
	if packet.data == tcnFrame {
		data = data[:4]
	}
	return event{receive, s.now, id, data}
}

// Cross-check observed timing against this simulator's fixed profile.
// The checker never computes an input for a bridge election.
func checkClock(b timedBridge, now uint64) error {
	if !b.started || b.now != now || (b.root == b.id) != (b.helloAt != 0) {
		return fmt.Errorf("inconsistent bridge clock or Hello state")
	}
	due := b.helloAt
	if due != 0 && (due <= now || due-now > helloTicks) {
		return fmt.Errorf("invalid Hello deadline %d", due)
	}
	include := func(tick uint64) {
		if tick != 0 && (due == 0 || tick < due) {
			due = tick
		}
	}
	if c := b.change; c != nil {
		include(c.until)
		include(c.retry)
		for _, entry := range c.entries {
			if entry.seen <= math.MaxUint64-c.ageing {
				include(entry.seen + c.ageing)
			}
		}
	}
	for i, t := range b.timers {
		if (t.expires != 0) != b.ports[i].present || (t.pending && t.hold == 0) {
			return fmt.Errorf("inconsistent timers on port %04x", b.ports[i].id)
		}
		var phaseDue uint64
		if b.gates != nil {
			phaseDue = b.gates[i].due
		}
		include(t.expires)
		include(t.hold)
		include(phaseDue)
	}
	if due <= now || due != b.due {
		return fmt.Errorf("next deadline %d, want a future deadline %d", b.due, due)
	}
	return nil
}

// A delayed head holds later traffic behind it. Reordering is a separate,
// explicit intervention in fault runs. Other modes always have unit latency.
func (s *timedNetwork) enqueue(ch int, a arrival) {
	q := s.queues[ch]
	if len(q) > 0 {
		a.at = max(a.at, q[len(q)-1].at)
	}
	s.queues[ch] = append(slices.Clip(q), a)
}

func (s *timedNetwork) apply(d *driver, f fixture, i int, e event) ([]action, error) {
	old := s.nodes[i]
	b, tx, err := d.timed(old, e)
	if err != nil {
		return nil, fmt.Errorf("bridge %016x at %d: %w", old.id, e.now, err)
	}
	if err := checkClock(b, e.now); err != nil {
		return nil, fmt.Errorf("bridge %016x at %d: %w", b.id, e.now, err)
	}
	if e.kind == start {
		want := len(b.ports)
		for _, gate := range old.gates {
			if gate.phase == disabled {
				want--
			}
		}
		if len(tx) != want {
			return nil, fmt.Errorf("wrong number of initial transmissions from %016x", b.id)
		}
	}
	p := 0
	for _, a := range tx {
		if b.change != nil && a.data == tcnFrame {
			p = 0 // a TCN follows all Configuration BPDUs, independent of Port ID
			for p < len(b.ports) && b.ports[p].id != a.port {
				p++
			}
			if p == len(b.ports) || b.roles[p] != rootPort {
				return nil, fmt.Errorf("unexpected TCN from %016x/%04x", b.id, a.port)
			}
			ch := f.g.route[i][p]
			s.enqueue(ch, arrival{e.now + 1, a.data})
			continue
		}
		for p < len(b.ports) && b.ports[p].id != a.port {
			p++
		}
		if p == len(b.ports) || b.roles[p] != designated || old.timers[p].hold > e.now ||
			e.now > math.MaxUint64-holdTicks || b.timers[p].hold != e.now+holdTicks {
			return nil, fmt.Errorf("unexpected transmission from %016x/%04x", b.id, a.port)
		}
		data := a.data
		age := be.Uint16(data[27:])
		if be.Uint64(data[5:]) != b.root || be.Uint32(data[13:]) != b.cost ||
			be.Uint64(data[17:]) != b.id || be.Uint16(data[25:]) != a.port ||
			(age == 0) != (b.root == b.id) || age >= maxAgeTicks ||
			be.Uint16(data[29:]) != maxAgeTicks || be.Uint16(data[31:]) != helloTicks ||
			be.Uint16(data[33:]) != 3840 {
			return nil, fmt.Errorf("inconsistent advertisement from %016x/%04x", b.id, a.port)
		}
		ch := f.g.route[i][p]
		// Silence the preferred direction only. The other parallel line
		// continues carrying fresh information in the backup scenario.
		drop := silence(f) && ch == 0 && e.now >= silenceFrom && e.now < silenceUntil
		if f.name == "tcn-retry" && ch == 0 && data[4]&128 != 0 && e.now < retryTick {
			drop = true
		}
		if !drop {
			s.enqueue(ch, arrival{e.now + 1, data})
		}
		p++
	}
	s.nodes[i] = b
	return tx, nil
}

// Check the graph only between Hello waves, never while in transit.
func (s timedNetwork) stable(g *topology, useActions bool) error {
	for ch, q := range s.queues {
		if len(q) != 0 {
			return fmt.Errorf("channel %d not drained", ch)
		}
	}
	snapshot := network{nodes: make([]bridge, len(s.nodes))}
	for i, b := range s.nodes {
		snapshot.nodes[i] = b.bridge
	}
	if useActions {
		return reference(g).verifyTree(g, snapshot, func(x endpoint) bool {
			return s.nodes[x.node].gates[x.port].forward
		})
	}
	return reference(g).verify(g, snapshot)
}
