// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"fmt"
)

type liveBridge struct {
	rapidBridge
	helloAt, deadline uint64
	clocks            []livePort
}

type livePort struct {
	expires, epoch, tcUntil uint64
	flush                   bool
}

// Kind 10 extends the kind 9 snapshot before the inner event tag. Only
// Receive carries a link epoch. Deadline and flush are observations.
func (b liveBridge) liveRequest(e event, epoch uint64) (event, error) {
	n := len(b.ports)
	if len(b.clocks) != n && (b.started || b.clocks != nil) || e.kind != receive && epoch != 0 {
		return event{}, invalid
	}
	base, err := b.rapidBridge.request(event{})
	if err != nil {
		return event{}, err
	}
	buf := base.data[:len(base.data)-1] // remove the kind 9 inner event tag
	buf = be.AppendUint64(buf, b.helloAt)
	for i := range b.ports {
		var c livePort
		if b.clocks != nil {
			c = b.clocks[i]
		}
		buf = be.AppendUint64(buf, c.expires)
		buf = be.AppendUint64(buf, c.epoch)
		buf = be.AppendUint64(buf, c.tcUntil)
	}
	buf = append(buf, e.kind)
	if e.kind == receive {
		buf = be.AppendUint64(buf, epoch)
	}
	if len(e.data) > 65535-22-len(buf) {
		return event{}, invalid
	}
	return event{10, e.now, e.ingress, append(buf, e.data...)}, nil
}

func (d *driver) liveStep(b liveBridge, e event, epoch uint64) (liveBridge, []rapidAction, error) {
	req, err := b.liveRequest(e, epoch)
	if err != nil {
		return b, nil, err
	}
	raw, err := d.call(bridge{}, req)
	if err != nil {
		return b, nil, err
	}
	return parseLive(b, e.now, raw)
}

// Check the wire profile while preserving all flag bits for the protocol.
func liveProfile(f []byte) bool {
	if !liveFields(f) || be.Uint32(f) != 0x00000202 {
		return false
	}
	switch f[4] &^ 1 {
	case 4, 8, 12, 14, 24, 28, 56, 60, 120:
		return true
	}
	return false
}

func liveFields(f []byte) bool {
	return len(f) == 36 && f[35] == 0 &&
		be.Uint16(f[25:])&4095 != 0 && be.Uint16(f[27:]) < 5120 && be.Uint16(f[29:]) == 5120 &&
		be.Uint16(f[31:]) == 512 && be.Uint16(f[33:]) == 3840
}

func parseLive(b liveBridge, tick uint64, raw []byte) (liveBridge, []rapidAction, error) {
	return parseLiveOutput(b, tick, raw, 0, func(_ int, f []byte) bool { return liveProfile(f) })
}

// Retained vectors are always RSTP. Only the TX format and an additional
// migration deadline vary between the two envelopes.
func parseLiveOutput(b liveBridge, tick uint64, raw []byte, migrationDue uint64, validTX func(int, []byte) bool) (liveBridge, []rapidAction, error) {
	n := len(b.ports)
	tail := 16 + 25*n
	if n > 255 || len(raw) < 18+60*n+15+n+tail || be.Uint64(raw) != b.id || int(raw[8]) != n ||
		raw[9] != 1 || be.Uint64(raw[10:]) != tick || tick < b.now {
		return b, nil, errors.New("invalid timed RSTP snapshot header or clock")
	}
	timers := raw[len(raw)-tail:]
	raw = raw[18 : len(raw)-tail]
	next := liveBridge{
		rapidBridge: rapidBridge{bridge: bridge{id: b.id, ports: make([]port, n)}, started: true, now: tick, gates: make([]portGate, n)},
		helloAt:     be.Uint64(timers),
		deadline:    be.Uint64(timers[8:]),
		clocks:      make([]livePort, n),
	}
	timers = timers[16:]
	if next.helloAt <= tick || next.helloAt-tick > 512 {
		return b, nil, errors.New("invalid timed RSTP Hello clock")
	}
	first := next.helloAt
	if migrationDue != 0 && migrationDue < first {
		first = migrationDue
	}
	for i, p := range b.ports {
		if be.Uint16(raw) != p.id || be.Uint16(raw[2:]) != p.cost || raw[4] > 1 || raw[40] != 0 {
			return b, nil, fmt.Errorf("invalid timed RSTP port %04x", p.id)
		}
		p.present = raw[4] == 1
		copy(p.best[:], raw[5:40])
		if p.present && (!liveProfile(raw[5:41]) || p.best[4]&12 != 12) || !p.present && p.best != (bpdu{}) {
			return b, nil, fmt.Errorf("invalid retained RST BPDU on %04x", p.id)
		}
		g := portGate{phase: raw[41], since: be.Uint64(raw[42:]), due: be.Uint64(raw[50:]), learn: raw[58] == 1, forward: raw[59] == 1}
		if g.phase > forwarding || raw[58] != boolByte(g.phase >= learning) || raw[59] != boolByte(g.phase == forwarding) {
			return b, nil, fmt.Errorf("invalid timed RSTP controls on %04x", p.id)
		}
		if g.phase == listening || g.phase == learning {
			if g.since > tick || g.due <= tick || g.due-g.since != 3840 {
				return b, nil, fmt.Errorf("invalid timed RSTP gate deadline on %04x", p.id)
			}
		} else if g.since != 0 || g.due != 0 {
			return b, nil, fmt.Errorf("unexpected timed RSTP gate timer on %04x", p.id)
		}
		c := livePort{expires: be.Uint64(timers), epoch: be.Uint64(timers[8:]), tcUntil: be.Uint64(timers[16:]), flush: timers[24] == 1}
		// A peer can be live without contributing a designated vector.
		if timers[24] > 1 || c.expires == 0 && (p.present || g.phase >= listening) ||
			g.phase == disabled && (c.expires != 0 || c.tcUntil != 0) ||
			c.expires != 0 && (c.expires <= tick || c.expires-tick > 1536) ||
			c.tcUntil != 0 && (c.tcUntil <= tick || c.tcUntil-tick > 1024) {
			return b, nil, fmt.Errorf("invalid timed RSTP port state on %04x", p.id)
		}
		for _, due := range [...]uint64{g.due, c.expires, c.tcUntil} {
			if due != 0 && due < first {
				first = due
			}
		}
		next.ports[i], next.gates[i], next.clocks[i] = p, g, c
		raw, timers = raw[60:], timers[25:]
	}
	if first != next.deadline {
		return b, nil, errors.New("invalid timed RSTP wakeup")
	}
	next.root, next.cost, next.parent = be.Uint64(raw), be.Uint32(raw[8:]), be.Uint16(raw[12:])
	next.roles = bytes.Clone(raw[14 : 14+n])
	parents := 0
	for i, r := range next.roles {
		phase := next.gates[i].phase
		// A cold Designated port stays closed until it hears a live peer.
		if r > 3 || (r == rootPort) != (next.ports[i].id == next.parent) ||
			(r == blocked || r == 3) && phase > blocking || phase == disabled && r != blocked ||
			r == rootPort && (!next.ports[i].present || phase <= blocking) {
			return b, nil, errors.New("inconsistent timed RSTP role and gate")
		}
		if r == rootPort {
			parents++
		}
	}
	if (next.parent == 0) != (next.root == next.id) || (next.parent == 0) != (next.cost == 0) || parents != int(boolByte(next.parent != 0)) {
		return b, nil, errors.New("inconsistent timed RSTP root")
	}
	count := int(raw[14+n])
	raw = raw[15+n:]
	if count > n || len(raw) != 38*count {
		return b, nil, errors.New("invalid timed RSTP transmission count")
	}
	tx := make([]rapidAction, count)
	// The driver emits at most one frame per active port in snapshot order.
	j := 0
	for i := range tx {
		tx[i].port = be.Uint16(raw)
		for j < n && next.ports[j].id != tx[i].port {
			j++
		}
		if j == n || next.gates[j].phase == disabled || !validTX(j, raw[2:38]) {
			return b, nil, errors.New("invalid timed RSTP transmission")
		}
		if raw[4] == 2 {
			flags := raw[6]
			g := next.gates[j]
			if (flags&16 != 0) != g.learn || (flags&32 != 0) != g.forward {
				return b, nil, errors.New("timed RSTP flags disagree with gate")
			}
		}
		j++
		copy(tx[i].data[:], raw[2:38])
		raw = raw[38:]
	}
	return next, tx, nil
}
