// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"slices"
)

// Inner event tags in the kind 11 envelope. Enable retains tag 5.
const (
	mcheck     byte = 6
	resetGuard byte = 7
)

type mixedBridge struct {
	liveBridge
	modes []portMode
}

type portMode struct {
	classic, edge, guard, tripped, proposed bool
	until                                   uint64
}

type mixedAction struct {
	port uint16
	data []byte
}

func (b mixedBridge) mixedRequest(e event, epoch uint64) (event, error) {
	n := len(b.ports)
	if len(b.modes) != n && (b.started || b.modes != nil) {
		return event{}, invalid
	}
	if (e.kind == mcheck || e.kind == resetGuard) && (e.ingress == 0 || len(e.data) != 0) {
		return event{}, invalid
	}
	req, err := b.liveRequest(e, epoch)
	if err != nil {
		return event{}, err
	}
	if len(req.data) > 65535-22-9*n {
		return event{}, invalid
	}
	// Insert the per-port modes before the event tag. The RX epoch and
	// actual BPDU length are preserved, including for malformed inputs.
	tag := len(req.data) - len(e.data) - 1
	if e.kind == receive {
		tag -= 8
	}
	modes := make([]byte, 9*n)
	for i, m := range b.modes {
		modes[9*i] = boolByte(m.classic) | boolByte(m.edge)<<1 | boolByte(m.guard)<<2 | boolByte(m.tripped)<<3 | boolByte(m.proposed)<<4
		be.PutUint64(modes[9*i+1:], m.until)
	}
	req.kind = 11
	req.data = slices.Insert(req.data, tag, modes...)
	return req, nil
}

func (d *driver) mixedStep(b mixedBridge, e event, epoch uint64) (mixedBridge, []mixedAction, error) {
	req, err := b.mixedRequest(e, epoch)
	if err != nil {
		return b, nil, err
	}
	raw, err := d.call(bridge{}, req)
	if err != nil {
		return b, nil, err
	}
	return parseMixed(b, e.now, raw)
}

func parseMixed(b mixedBridge, tick uint64, raw []byte) (mixedBridge, []mixedAction, error) {
	n := len(b.ports)
	if n > 255 || len(raw) < 9*n {
		return b, nil, errors.New("invalid migration snapshot size")
	}
	tail := raw[len(raw)-9*n:]
	raw = raw[:len(raw)-9*n]
	modes := make([]portMode, n)
	var first uint64
	for i := range modes {
		flags, until := tail[0], be.Uint64(tail[1:])
		if flags&0xe0 != 0 || until != 0 && (until <= tick || until-tick > 768) {
			return b, nil, fmt.Errorf("invalid migration mode on %04x", b.ports[i].id)
		}
		modes[i] = portMode{classic: flags&1 != 0, edge: flags&2 != 0, guard: flags&4 != 0, tripped: flags&8 != 0, proposed: flags&16 != 0, until: until}
		if until != 0 && (first == 0 || until < first) {
			first = until
		}
		tail = tail[9:]
	}
	validTX := func(i int, f []byte) bool {
		if modes[i].classic {
			// A classic Config occupies 35 bytes in a zero-padded TX
			// slot. Its port number uses the low eight bits.
			return liveFields(f) && be.Uint32(f) == 0 && f[4]&^0x81 == 0 && f[26] != 0
		}
		return liveProfile(f)
	}
	next, slots, err := parseLiveOutput(b.liveBridge, tick, raw, first, validTX)
	if err != nil {
		return b, nil, err
	}
	for i, m := range modes {
		if m.proposed && (m.classic || m.edge || next.roles[i] != designated || next.gates[i].forward) {
			return b, nil, fmt.Errorf("invalid pending proposal on %04x", b.ports[i].id)
		}
		if m.tripped && next.gates[i].phase != disabled {
			return b, nil, fmt.Errorf("tripped guard on active port %04x", b.ports[i].id)
		}
	}
	tx := make([]mixedAction, len(slots))
	for i := range slots {
		data := slots[i].data[:]
		if data[2] == 0 {
			data = data[:frameLen:frameLen]
		}
		tx[i] = mixedAction{port: slots[i].port, data: data}
	}
	return mixedBridge{liveBridge: next, modes: modes}, tx, nil
}
