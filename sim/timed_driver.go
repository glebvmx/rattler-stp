// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
)

// A timed request sets the high bit of the request length. Both modes have
// the same 65535-byte payload bound and use untagged response lengths.
const timedFrame uint32 = 1 << 31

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
	return buf
}

func (d *driver) timed(b timedBridge, e event) (timedBridge, []action, error) {
	const fixed = 9 + 23 + 13
	n := len(b.ports)
	if len(b.timers) != n {
		return b, nil, errors.New("wrong number of port timers")
	}
	if n > 255 || len(e.data) > 65535-fixed-57*n {
		return b, nil, errors.New("request exceeds wire format limits")
	}
	buf := b.appendTimedState(make([]byte, 4, 4+fixed+57*n+len(e.data)))
	raw, err := d.exchange(buf, e, timedFrame)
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
	next.due = be.Uint64(raw)
	if next.due != 0 && next.due <= next.now {
		return b, nil, errors.New("non-advancing deadline")
	}
	state, tx, err := parseActions(state, raw[8:])
	if err != nil {
		return b, nil, err
	}
	next.bridge = state
	return next, tx, nil
}
