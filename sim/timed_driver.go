// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"slices"
)

// Request lengths carry the mode in the two high bits. Response lengths
// are untagged. All modes use the same 65535-byte payload bound.
const (
	timedFrame  uint32 = 0x80000000
	fsmFrame    uint32 = 0xc0000000
	changeFrame uint32 = 0x40000000
)

type portTimer struct {
	expires, hold uint64
	pending       bool
}

type timedBridge struct {
	bridge
	started              bool
	now, helloAt         uint64
	maxAge, hello, delay uint16
	due                  uint64 // Next wake-up returned by Rattler. Zero denotes no deadline.
	timers               []portTimer
	gates                []portGate   // nil in timed mode, non-nil even on an isolated FSM bridge
	change               *changeState // present only with topology change processing
}

func newTimed(b bridge) timedBridge {
	return timedBridge{bridge: b, maxAge: 5120, hello: 512, delay: 3840, timers: make([]portTimer, len(b.ports))}
}

func boolByte(v bool) byte {
	if v {
		return 1
	}
	return 0
}

// Observation fields, including due, never feed back into the Rattler state.
func (b timedBridge) appendTimedState(buf []byte) []byte {
	buf = b.appendState(buf)
	buf = append(buf, boolByte(b.started))
	buf = be.AppendUint64(buf, b.now)
	buf = be.AppendUint64(buf, b.helloAt)
	buf = be.AppendUint16(buf, b.maxAge)
	buf = be.AppendUint16(buf, b.hello)
	buf = be.AppendUint16(buf, b.delay)
	for _, t := range b.timers {
		buf = be.AppendUint64(buf, t.expires)
		buf = be.AppendUint64(buf, t.hold)
		buf = append(buf, boolByte(t.pending))
	}
	for _, g := range b.gates {
		buf = append(buf, g.phase)
		buf = be.AppendUint64(buf, g.since)
		buf = be.AppendUint64(buf, g.due)
	}
	if b.change != nil {
		buf = b.change.appendState(buf)
	}
	return buf
}

func (d *driver) timed(b timedBridge, e event) (timedBridge, []action, error) {
	fixed := 9 + 23 + 13
	n := len(b.ports)
	if len(b.timers) != n {
		return b, nil, errors.New("wrong number of port timers")
	}
	mode, perPort := timedFrame, 57
	if b.gates != nil {
		if len(b.gates) != n {
			return b, nil, errors.New("wrong number of port states")
		}
		mode, perPort = fsmFrame, perPort+17
	}
	if c := b.change; c != nil {
		if b.gates == nil || len(c.ack) != n || len(c.entries) > 255 {
			return b, nil, errors.New("invalid topology state dimensions")
		}
		mode, perPort = changeFrame, perPort+1
		fixed += 18 + 18*len(c.entries)
	}
	if n > 255 || len(e.data) > 65535-fixed-perPort*n {
		return b, nil, errors.New("request exceeds wire format limits")
	}
	buf := b.appendTimedState(make([]byte, 4, 4+fixed+perPort*n+len(e.data)))
	raw, err := d.exchange(buf, e, mode)
	if err != nil {
		return b, nil, err
	}
	next, tx, err := parseTimed(b, raw)
	if err != nil {
		return b, nil, err
	}
	if !next.started || next.now != e.now {
		return b, nil, errors.New("unexpected clock in timed response")
	}
	if b.gates != nil {
		if err := checkGates(b, next, e, tx); err != nil {
			return b, nil, err
		}
	}
	if b.change != nil {
		if err := checkChange(b, next, e, tx); err != nil {
			return b, nil, err
		}
	}
	return next, tx, nil
}

func parseTimed(b timedBridge, raw []byte) (timedBridge, []action, error) {
	state, raw, err := parseState(b.bridge, raw)
	if err != nil {
		return b, nil, err
	}
	n := len(state.ports)
	if len(raw) < 23+17*n+8 || raw[0] > 1 {
		return b, nil, errors.New("invalid timer header")
	}
	next := newTimed(state)
	next.started, next.now, next.helloAt = raw[0] == 1, be.Uint64(raw[1:]), be.Uint64(raw[9:])
	next.maxAge, next.hello, next.delay = be.Uint16(raw[17:]), be.Uint16(raw[19:]), be.Uint16(raw[21:])
	raw = raw[23:]
	for i := range next.timers {
		if raw[16] > 1 {
			return b, nil, fmt.Errorf("invalid pending flag on %04x", state.ports[i].id)
		}
		next.timers[i] = portTimer{be.Uint64(raw), be.Uint64(raw[8:]), raw[16] == 1}
		raw = raw[17:]
	}
	if b.gates != nil {
		if len(raw) < 19*n+8 {
			return b, nil, errors.New("short port state response")
		}
		next.gates = make([]portGate, n)
		for i := range next.gates {
			if raw[0] > forwarding {
				return b, nil, fmt.Errorf("invalid phase on %04x", state.ports[i].id)
			}
			next.gates[i] = portGate{phase: raw[0], since: be.Uint64(raw[1:]), due: be.Uint64(raw[9:])}
			raw = raw[17:]
		}
		if b.change != nil {
			next.change, raw, err = parseChange(raw, n)
			if err != nil {
				return b, nil, err
			}
		}
		if len(raw) < 2*n+8 {
			return b, nil, errors.New("short port controls")
		}
		for i := range next.gates {
			if raw[0] > 1 || raw[1] > 1 {
				return b, nil, fmt.Errorf("invalid port actions on %04x", state.ports[i].id)
			}
			next.gates[i].learn, next.gates[i].forward = raw[0] == 1, raw[1] == 1
			raw = raw[2:]
		}
	}
	var tcn uint16
	if next.change != nil {
		if len(raw) < 18 {
			return b, nil, errors.New("short topology actions")
		}
		next.change.ageing = be.Uint64(raw)
		tcn = be.Uint16(raw[8:])
		raw = raw[10:]
		if tcn != 0 {
			if len(raw) < 12 || !slices.Equal(raw[:4], tcnFrame[:4]) {
				return b, nil, errors.New("invalid TCN BPDU")
			}
			raw = raw[4:]
		}
	}
	next.due = be.Uint64(raw)
	if next.due != 0 && next.due <= next.now {
		return b, nil, errors.New("non-advancing deadline")
	}
	state, tx, err := parseActions(state, raw[8:])
	if err != nil {
		return b, nil, err
	}
	next.bridge = state
	if tcn != 0 {
		tx = append(tx, action{tcn, tcnFrame})
	}
	return next, tx, nil
}
