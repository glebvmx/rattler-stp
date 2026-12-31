// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"slices"
)

// Independent kind-10 oracle. Inputs are a clean initial bridge or a
// previously compared snapshot. No driver requests or driver decoders.
type priorityKey [5]uint64

func refPriority(f []byte) priorityKey {
	return priorityKey{binary.BigEndian.Uint64(f[5:]), uint64(binary.BigEndian.Uint32(f[13:])), binary.BigEndian.Uint64(f[17:]), uint64(binary.BigEndian.Uint16(f[25:])), 0}
}

func validAdvertisement(f []byte) bool {
	if len(f) != 36 || binary.BigEndian.Uint32(f) != 0x202 || f[35] != 0 || binary.BigEndian.Uint16(f[25:])%4096 == 0 || binary.BigEndian.Uint16(f[27:]) >= 5120 || !slices.Equal(f[29:35], []byte{20, 0, 2, 0, 15, 0}) {
		return false
	}
	return slices.Contains([]byte{4, 8, 12, 14, 24, 28, 56, 60, 120}, f[4]&0xfe)
}

func outgoing(k priorityKey, age uint16, flags byte) (f [36]byte) {
	f[2], f[3], f[4] = 2, 2, flags
	binary.BigEndian.PutUint64(f[5:], k[0])
	binary.BigEndian.PutUint32(f[13:], uint32(k[1]))
	binary.BigEndian.PutUint64(f[17:], k[2])
	binary.BigEndian.PutUint16(f[25:], uint16(k[3]))
	binary.BigEndian.PutUint16(f[27:], age)
	f[29], f[31], f[33] = 20, 2, 15
	return
}

func refGate(g portGate, role byte, on, live, reset, sync, echo bool, t uint64) (portGate, error) {
	switch {
	case !on:
		return portGate{}, nil
	case !live || role != rootPort && role != designated:
		return portGate{phase: blocking}, nil
	case role == rootPort && sync || role == designated && echo && !reset:
		return portGate{phase: forwarding, learn: true, forward: true}, nil
	case !reset && (g.forward || g.due > t):
		return g, nil
	case !reset && g.phase == learning:
		return portGate{phase: forwarding, learn: true, forward: true}, nil
	}
	if t > math.MaxUint64-3840 {
		return portGate{}, overflow
	}
	phase := listening
	if !reset && g.phase == listening {
		phase = learning
	}
	return portGate{phase: phase, since: t, due: t + 3840, learn: phase == learning}, nil
}

func referenceLive(old liveBridge, e event, epoch uint64, reclassify bool) (liveBridge, []rapidAction, error) {
	fail := func(err error) (liveBridge, []rapidAction, error) { return old, nil, err }
	t := e.now
	n := len(old.ports)
	rx := e.kind == receive
	if n > 255 || (e.kind == start) == old.started || t < old.now || old.deadline != 0 && (t > old.deadline || t == old.deadline && e.kind != advance) {
		return fail(invalid)
	}
	if !rx && (epoch != 0 || len(e.data) != 0) || rx && !validAdvertisement(e.data) {
		return fail(invalid)
	}
	target := -1
	switch e.kind {
	case start, advance:
		if e.ingress != 0 {
			return fail(invalid)
		}
	case receive, enable, disable:
		target = slices.IndexFunc(old.ports, func(p port) bool { return p.id == e.ingress })
		if target < 0 {
			return fail(invalid)
		}
	default:
		return fail(invalid)
	}
	b := liveBridge{rapidBridge: rapidBridge{bridge: bridge{id: old.id, ports: make([]port, n), roles: make([]byte, n)}, started: true, now: t, gates: make([]portGate, n)}, clocks: make([]livePort, n), helloAt: old.helloAt}
	copy(b.ports, old.ports)
	copy(b.clocks, old.clocks)
	periodic := !old.started || b.helloAt == t
	if periodic {
		if t > math.MaxUint64-512 {
			return fail(overflow)
		}
		b.helloAt = t + 512
	}
	prev := make([]portGate, n)
	copy(prev, old.gates)
	var incoming priorityKey
	var flags byte
	if rx {
		incoming = refPriority(e.data)
		flags = e.data[4]
	}
	on := make([]bool, n)
	winner := priorityKey{b.id, 0, b.id, 0, 0}
	var age uint16
	var used [4096]bool
	for i := range b.ports {
		p, c := &b.ports[i], &b.clocks[i]
		num := p.id & 4095
		if num == 0 || used[num] || p.cost == 0 || i > 0 && b.ports[i-1].id >= p.id {
			return fail(invalid)
		}
		used[num] = true
		on[i] = !old.started || prev[i].phase != disabled
		if c.tcUntil <= t {
			c.tcUntil = 0
		}
		if c.expires <= t {
			c.expires = 0
			p.present = false
			p.best = bpdu{}
		}
		if i == target {
			if rx {
				if !on[i] || c.epoch != epoch {
					return fail(invalid)
				}
				if reclassify {
					c.expires = 0
					p.present = false
					p.best = bpdu{}
				}
				ours := priorityKey{old.root, uint64(old.cost), b.id, uint64(p.id), 0}
				accepts := !reclassify && old.parent != p.id
				if p.present {
					k := refPriority(p.best[:])
					accepts = accepts && slices.Compare(ours[:], k[:]) < 0
				}
				if flags&254 != 120 || accepts && incoming == ours {
					ttl := min(uint64(1536), 5120-uint64(binary.BigEndian.Uint16(e.data[27:])))
					if t > math.MaxUint64-ttl {
						return fail(overflow)
					}
					c.expires = t + ttl
					p.present = flags&12 == 12
					p.best = bpdu{}
					if p.present {
						copy(p.best[:], e.data)
					}
				}
			} else {
				if on[i] == (e.kind == enable) {
					return fail(invalid)
				}
				if c.epoch == math.MaxUint64 {
					return fail(overflow)
				}
				on[i] = !on[i]
				*c = livePort{epoch: c.epoch + 1}
				p.present = false
				p.best = bpdu{}
			}
		}
		if !p.present {
			continue
		}
		k := refPriority(p.best[:])
		k[1] += uint64(p.cost)
		k[4] = uint64(p.id)
		if k[1] > math.MaxUint32 {
			return fail(overflow)
		}
		if k[0] < b.id && k[2] != b.id && slices.Compare(k[:], winner[:]) < 0 {
			winner = k
			age = binary.BigEndian.Uint16(p.best[27:]) + 256
		}
	}
	b.root, b.cost, b.parent = winner[0], uint32(winner[1]), uint16(winner[4])
	sync := flags&254 == 14 && b.parent == e.ingress
	reset := sync || old.started && (b.root != old.root || b.parent != old.parent || b.cost != old.cost)
	changed, tc := false, false
	local := func(p port) priorityKey { return priorityKey{b.root, uint64(b.cost), b.id, uint64(p.id), 0} }
	for i, p := range b.ports {
		ours := local(p)
		r := designated
		switch {
		case !on[i]:
			r = blocked
		case p.id == b.parent:
			r = rootPort
		case p.present:
			other := refPriority(p.best[:])
			if slices.Compare(ours[:], other[:]) >= 0 {
				r = blocked
				if other[2] == b.id {
					r = 3
				}
			}
		}
		b.roles[i] = r
		echo := !reclassify && i == target && flags&254 == 120 && incoming == ours
		if i == target && flags&1 != 0 && (r == rootPort || r == designated) && (flags&254 != 120 || echo) {
			tc = true
		}
		g, err := refGate(prev[i], r, on[i], b.clocks[i].expires > t, reset || reclassify && i == target, sync, echo, t)
		if err != nil {
			return fail(err)
		}
		b.gates[i] = g
		changed = changed || g.forward != prev[i].forward
	}
	b.deadline = b.helloAt
	var tx []rapidAction
	for i, p := range b.ports {
		g, c, r := b.gates[i], &b.clocks[i], b.roles[i]
		notify := changed || tc && i != target
		c.flush = notify || prev[i].learn && !g.learn
		if r != rootPort && r != designated {
			c.tcUntil = 0
		} else if notify {
			if t > math.MaxUint64-1024 {
				return fail(overflow)
			}
			c.tcUntil = t + 1024
		}
		for _, due := range []uint64{g.due, c.expires, c.tcUntil} {
			if due > 0 {
				b.deadline = min(b.deadline, due)
			}
		}
		if !on[i] {
			continue
		}
		var mark byte
		if c.tcUntil > 0 {
			mark = 1
		}
		if sync && i == target {
			f := [36]byte(e.data)
			f[4] = 120 | mark
			tx = append(tx, rapidAction{p.id, f})
		} else if age < 5120 && (periodic || reset || i == target && e.kind == enable) {
			code := [4]byte{4, 8, 12, 4}[r]
			if g.learn {
				code |= 16
			} else if r == designated {
				code |= 2
			}
			if g.forward {
				code |= 32
			}
			tx = append(tx, rapidAction{p.id, outgoing(local(p), age, code|mark)})
		}
	}
	return b, tx, nil
}

func differentialStep(d *driver, old liveBridge, e event, epoch uint64) (liveBridge, []rapidAction, error) {
	want, frames, werr := referenceLive(old, e, epoch, false)
	got, tx, err := d.liveStep(old, e, epoch)
	if err != werr || !slices.Equal(frames, tx) || !slices.Equal(liveObserved(nil, want), liveObserved(nil, got)) {
		return old, nil, fmt.Errorf("RSTP divergence at tick %d event %d port %04x epoch %d input %x: driver %+v %x %v, reference %+v %x %v", e.now, e.kind, e.ingress, epoch, e.data, got, tx, err, want, frames, werr)
	}
	return got, tx, err
}
