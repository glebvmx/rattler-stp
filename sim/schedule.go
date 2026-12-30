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
	timer bool
	index int // bridge for Advance, directed channel for Receive
}

func (e scheduled) String() string {
	if e.timer {
		return fmt.Sprintf("%d@t%d", e.at, e.index)
	}
	return fmt.Sprintf("%d@c%d", e.at, e.index)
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
}

// States and queued frames are immutable. fire replaces the affected bridge
// and queue slices, so branches can share their unchanged entries.
func (s timedNetwork) clone() timedNetwork {
	return timedNetwork{s.now, slices.Clone(s.nodes), slices.Clone(s.queues)}
}

// Use only the deadlines returned by Rattler. Process all timers at a tick
// in bridge index order before exploring any simultaneous FIFO deliveries.
func (s timedNetwork) choices(limit uint64) []scheduled {
	var out []scheduled
	for i, b := range s.nodes {
		if b.due != 0 && b.due <= limit && (len(out) == 0 || b.due < limit) {
			limit = b.due
			out = []scheduled{{limit, true, i}}
		}
	}
	for ch, q := range s.queues {
		if len(q) == 0 || q[0].at > limit {
			continue
		}
		if q[0].at < limit {
			limit, out = q[0].at, out[:0]
		}
		if len(out) == 0 || !out[0].timer {
			out = append(out, scheduled{limit, false, ch})
		}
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
	if choice.timer {
		return s.apply(d, f, choice.index, event{kind: advance, now: s.now})
	}
	ch := choice.index
	x := f.g.to[ch]
	packet := s.queues[ch][0]
	s.queues[ch] = s.queues[ch][1:]
	return s.apply(d, f, x.node, event{receive, s.now, s.nodes[x.node].ports[x.port].id, packet.data[:]})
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
	for i, t := range b.timers {
		if (t.expires != 0) != b.ports[i].present || (t.pending && t.hold == 0) {
			return fmt.Errorf("inconsistent timers on port %04x", b.ports[i].id)
		}
		var phaseDue uint64
		if b.gates != nil {
			phaseDue = b.gates[i].due
		}
		for _, tick := range [...]uint64{t.expires, t.hold, phaseDue} {
			if tick != 0 && (due == 0 || tick < due) {
				due = tick
			}
		}
	}
	if due <= now || due != b.due {
		return fmt.Errorf("next deadline %d, want a future deadline %d", b.due, due)
	}
	return nil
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
	if e.kind == start && len(tx) != len(b.ports) {
		return nil, fmt.Errorf("missing initial transmission from %016x", b.id)
	}
	p := 0
	for _, a := range tx {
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
		if !(silence(f) && ch == 0 && e.now >= silenceFrom && e.now < silenceUntil) {
			s.queues[ch] = append(slices.Clone(s.queues[ch]), arrival{e.now + 1, data})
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
