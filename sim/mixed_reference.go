// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"reflect"
	"slices"
)

// Translate a migration input to a timed event, then project the predicted
// state and transmissions onto the per-port wire profile.
func referenceMixed(old mixedBridge, e event, epoch uint64) (mixedBridge, []mixedAction, error) {
	fail := func(err error) (mixedBridge, []mixedAction, error) { return old, nil, err }
	t := e.now
	if old.deadline != 0 && (t > old.deadline || t == old.deadline && e.kind != advance) {
		return fail(invalid)
	}
	modes := make([]portMode, len(old.ports))
	copy(modes, old.modes)
	var seen [256]bool
	inner := e
	transition := false
	for i, p := range old.ports {
		m := &modes[i]
		id := byte(p.id)
		if id == 0 || seen[id] || m.guard && !m.edge || !old.started && (m.classic || m.tripped || m.proposed || m.until != 0) {
			return fail(invalid)
		}
		seen[id] = true
		if m.until <= t {
			m.until = 0
		}
		if p.id != e.ingress {
			continue
		}
		if !old.started || m.tripped != (e.kind == resetGuard) {
			return fail(invalid)
		}
		switch e.kind {
		case mcheck:
			if m.edge || old.gates[i].phase == disabled {
				return fail(invalid)
			}
			m.classic, m.until = false, 0
			inner.kind = disable
		case resetGuard:
			m.tripped = false
			inner.kind = enable
		case receive:
			if epoch != old.clocks[i].epoch || old.gates[i].phase == disabled || len(e.data) < 4 {
				return fail(invalid)
			}
			header := binary.BigEndian.Uint32(e.data)
			if header != 0 && header != 128 && header != 0x202 {
				return fail(invalid)
			}
			if m.guard {
				m.tripped = true
				inner = event{disable, t, p.id, nil}
				epoch = 0
				continue
			}
			was := m.classic
			if header == 0 {
				if len(e.data) != 35 || e.data[4]&126 != 0 || e.data[26] == 0 {
					return fail(invalid)
				}
				f := append(slices.Clone(e.data), 0)
				f[2], f[3], f[4] = 2, 2, 12|f[4]&1
				if !validAdvertisement(f) {
					return fail(invalid)
				}
				inner.data = f
				if t > math.MaxUint64-768 {
					return fail(overflow)
				}
				m.classic, m.until = true, t+768
			} else {
				if !validAdvertisement(e.data) {
					return fail(invalid)
				}
				m.classic = m.until > t
			}
			transition = m.edge || was != m.classic
			if transition {
				m.edge, m.proposed = false, false
			}
			if header == 0x202 && (m.classic || !transition && !m.proposed && e.data[4]&254 == 120) {
				inner = event{kind: advance, now: t}
				epoch = 0
			}
		}
	}
	live, frames, err := referenceLive(old.liveBridge, inner, epoch, transition)
	if err != nil {
		return fail(err)
	}
	if e.kind == mcheck {
		down := live
		live, frames, err = referenceLive(down, event{enable, t, e.ingress, nil}, 0, false)
		if err != nil {
			return fail(err)
		}
		for i := range live.clocks {
			live.clocks[i].flush = down.clocks[i].flush
		}
	}
	live.deadline = live.helloAt
	changed := live.root != old.root || live.cost != old.cost || live.parent != old.parent
	for i := range modes {
		m, g, c := &modes[i], &live.gates[i], &live.clocks[i]
		if m.edge && g.phase != disabled {
			if t > math.MaxUint64-1536 {
				return fail(overflow)
			}
			*g = portGate{phase: forwarding, forward: true, learn: true}
			c.expires, c.tcUntil = t+1536, 0
		}
		if old.started && old.gates[i].learn && !g.learn {
			c.flush = true
		}
		if changed || live.roles[i] != designated || g.forward || old.started && old.clocks[i].epoch != c.epoch {
			m.proposed = false
		}
		for _, x := range []uint64{m.until, g.due, c.expires, c.tcUntil} {
			if x != 0 {
				live.deadline = min(live.deadline, x)
			}
		}
	}
	out := make([]mixedAction, 0, len(frames))
	for _, f := range frames {
		i := slices.IndexFunc(live.ports, func(p port) bool { return p.id == f.port })
		m := &modes[i]
		data := f.data[:]
		switch {
		case m.classic:
			if live.roles[i] != designated {
				continue
			}
			data = data[:35]
			data[2], data[3], data[4] = 0, 0, data[4]&1
		case m.edge:
			data[4] = 60 | data[4]&1
		default:
			if data[4]&254 != 28 {
				m.proposed = data[4]&254 == 14
			}
		}
		out = append(out, mixedAction{f.port, data})
	}
	return mixedBridge{live, modes}, out, nil
}

func differentialMixed(d *driver, old mixedBridge, e event, epoch uint64) (mixedBridge, []mixedAction, error) {
	want, frames, werr := referenceMixed(old, e, epoch)
	got, tx, err := d.mixedStep(old, e, epoch)
	if err != werr || !reflect.DeepEqual(frames, tx) || !reflect.DeepEqual(got, want) {
		return old, nil, fmt.Errorf("migration divergence at tick %d event %d port %04x epoch %d input %x: driver %+v %x %v, reference %+v %x %v", e.now, e.kind, e.ingress, epoch, e.data, got, tx, err, want, frames, werr)
	}
	return got, tx, err
}
