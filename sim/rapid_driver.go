// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"fmt"
)

type rapidBridge struct {
	bridge
	started  bool
	multiple bool // all ports are attached to the same shared segment
	shared   bool // fixed for every port in this cold-start experiment
	now      uint64
	gates    []portGate
}

type rapidAction struct {
	port uint16
	data [36]byte
}

// Only the first 35 octets of a proposal are kept in port.best. Restore the
// required zero Version 1 Length in the rapid snapshot. No classic decode.
func (b rapidBridge) request(e event) (event, error) {
	n := len(b.ports)
	if n > 255 || (len(b.gates) != n && (b.started || b.gates != nil)) ||
		len(e.data) > 65535-22-19-58*n {
		return event{}, invalid
	}
	buf := be.AppendUint64(nil, b.id)
	buf = append(buf, byte(n), boolByte(b.started))
	buf = be.AppendUint64(buf, b.now)
	for i, p := range b.ports {
		buf = be.AppendUint16(buf, p.id)
		buf = be.AppendUint16(buf, p.cost)
		buf = append(buf, boolByte(p.present))
		buf = append(buf, p.best[:]...)
		var g portGate
		if b.gates != nil {
			g = b.gates[i]
		}
		buf = append(buf, 0, g.phase)
		buf = be.AppendUint64(buf, g.since)
		buf = be.AppendUint64(buf, g.due)
	}
	buf = append(buf, e.kind)
	kind := byte(9)
	if b.shared {
		kind = 13
		if b.multiple {
			kind = 14
		}
	}
	return event{kind, e.now, e.ingress, append(buf, e.data...)}, nil
}

func (d *driver) rapidStep(b rapidBridge, e event) (rapidBridge, []rapidAction, error) {
	req, err := b.request(e)
	if err != nil {
		return b, nil, err
	}
	raw, err := d.call(bridge{}, req)
	if err != nil {
		return b, nil, err
	}
	return parseRapid(b, e.now, raw)
}

func rapidProfile(f []byte) bool {
	return len(f) == 36 && be.Uint32(f) == 0x00000202 && f[35] == 0 &&
		be.Uint16(f[25:])&4095 != 0 && be.Uint16(f[27:]) == 0 && be.Uint16(f[29:]) == 5120 &&
		be.Uint16(f[31:]) == 512 && be.Uint16(f[33:]) == 3840
}

func parseRapid(b rapidBridge, tick uint64, raw []byte) (rapidBridge, []rapidAction, error) {
	n := len(b.ports)
	if n > 255 || len(raw) < 18+60*n+15+n || be.Uint64(raw) != b.id || int(raw[8]) != n ||
		raw[9] != 1 || be.Uint64(raw[10:]) != tick || tick < b.now {
		return b, nil, errors.New("invalid RSTP snapshot header or clock")
	}
	next := rapidBridge{shared: b.shared, multiple: b.multiple, bridge: bridge{id: b.id, ports: make([]port, n)}, started: true, now: tick, gates: make([]portGate, n)}
	raw = raw[18:]
	for i, p := range b.ports {
		if be.Uint16(raw) != p.id || be.Uint16(raw[2:]) != p.cost || raw[4] > 1 || raw[40] != 0 {
			return b, nil, fmt.Errorf("invalid rapid port %04x", p.id)
		}
		p.present = raw[4] == 1
		copy(p.best[:], raw[5:40])
		if p.present && (!rapidProfile(raw[5:41]) || p.best[4] != 0x0e && !(b.shared && p.best[4] == 12)) || !p.present && p.best != (bpdu{}) {
			return b, nil, fmt.Errorf("invalid retained proposal on %04x", p.id)
		}
		g := portGate{phase: raw[41], since: be.Uint64(raw[42:]), due: be.Uint64(raw[50:]), learn: raw[58] == 1, forward: raw[59] == 1}
		if g.phase < blocking || g.phase > forwarding || raw[58] != boolByte(g.phase >= learning) || raw[59] != boolByte(g.phase == forwarding) {
			return b, nil, fmt.Errorf("invalid rapid controls on %04x", p.id)
		}
		if g.phase == listening || g.phase == learning {
			if g.since > tick || g.due <= tick || g.due-g.since != 3840 {
				return b, nil, fmt.Errorf("invalid rapid deadline on %04x", p.id)
			}
		} else if g.since != 0 || g.due != 0 {
			return b, nil, fmt.Errorf("unexpected rapid timer on %04x", p.id)
		}
		next.ports[i], next.gates[i] = p, g
		raw = raw[60:]
	}
	next.root, next.cost, next.parent = be.Uint64(raw), be.Uint32(raw[8:]), be.Uint16(raw[12:])
	next.roles = bytes.Clone(raw[14 : 14+n])
	parents := 0
	for i, r := range next.roles {
		g := next.gates[i]
		if r > 3 || (r == rootPort) != (next.ports[i].id == next.parent) ||
			(r == blocked || r == 3) != (g.phase == blocking) || r == rootPort && (!next.ports[i].present || !b.shared && !g.forward) || g.learn && !g.forward && !next.ports[i].present {
			return b, nil, errors.New("inconsistent rapid role and gate")
		}
		if r == rootPort {
			parents++
		}
	}
	if (next.parent == 0) != (next.root == next.id) || (next.parent == 0) != (next.cost == 0) || parents != int(boolByte(next.parent != 0)) {
		return b, nil, errors.New("inconsistent rapid root")
	}
	count := int(raw[14+n])
	raw = raw[15+n:]
	if count > n || len(raw) != 38*count {
		return b, nil, errors.New("invalid rapid transmission count")
	}
	tx := make([]rapidAction, count)
	for i := range tx {
		if !rapidProfile(raw[2:38]) || (b.shared && raw[6] != 12) || (!b.shared && raw[6] != 0x0e && raw[6] != 0x78 && raw[6] != 0x44) {
			return b, nil, errors.New("invalid rapid transmission")
		}
		tx[i].port = be.Uint16(raw)
		copy(tx[i].data[:], raw[2:38])
		raw = raw[38:]
	}
	return next, tx, nil
}
