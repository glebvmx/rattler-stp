// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"math"
	"slices"
)

// A TCN occupies just four bytes on the wire. Use its otherwise impossible
// type byte to distinguish it from a Configuration BPDU in the FIFO.
var tcnFrame = bpdu{0, 0, 0, 128}

type macEntry struct {
	mac  uint64
	port uint16
	seen uint64
}

type changeState struct {
	tc           bool
	until, retry uint64
	ack          []bool
	entries      []macEntry
	ageing       uint64 // observed lifetime, excluded from request state
}

func newChange(b bridge) timedBridge {
	s := newFSM(b)
	s.change = &changeState{ack: make([]bool, len(b.ports))}
	return s
}

func (c *changeState) appendState(buf []byte) []byte {
	buf = append(buf, boolByte(c.tc))
	buf = be.AppendUint64(buf, c.until)
	buf = be.AppendUint64(buf, c.retry)
	for _, ack := range c.ack {
		buf = append(buf, boolByte(ack))
	}
	buf = append(buf, byte(len(c.entries)))
	for _, e := range c.entries {
		buf = be.AppendUint64(buf, e.mac)
		buf = be.AppendUint16(buf, e.port)
		buf = be.AppendUint64(buf, e.seen)
	}
	return buf
}

func parseChange(raw []byte, n int) (*changeState, []byte, error) {
	if len(raw) < 18+n || raw[0] > 1 {
		return nil, nil, errors.New("invalid topology state")
	}
	c := &changeState{tc: raw[0] == 1, until: be.Uint64(raw[1:]), retry: be.Uint64(raw[9:]), ack: make([]bool, n)}
	for i, b := range raw[17 : 17+n] {
		if b > 1 {
			return nil, nil, errors.New("invalid TCA flag")
		}
		c.ack[i] = b == 1
	}
	count := int(raw[17+n])
	raw = raw[18+n:]
	if len(raw) < 18*count {
		return nil, nil, errors.New("truncated MAC table")
	}
	c.entries = make([]macEntry, count)
	for i := range c.entries {
		c.entries[i] = macEntry{be.Uint64(raw), be.Uint16(raw[8:]), be.Uint64(raw[10:])}
		raw = raw[18:]
	}
	return c, raw, nil
}

func lifetime(b timedBridge) uint64 {
	if b.change.tc {
		return uint64(b.delay)
	}
	return 300 * 256
}

// Use a MAC-keyed map to check the sorted table returned by Rattler. An
// entry expired under either the incoming or outgoing profile is gone.
func checkEntries(old, next timedBridge, e event) error {
	if len(old.change.entries) == 0 && len(next.change.entries) == 0 && e.kind != source {
		return nil
	}
	canLearn := func(id uint16) bool {
		for i, p := range next.ports {
			if p.id == id {
				return next.gates[i].learn
			}
		}
		return false
	}
	live := make(map[uint64]macEntry)
	for _, entry := range old.change.entries {
		if entry.seen <= e.now && e.now-entry.seen < min(lifetime(old), lifetime(next)) && canLearn(entry.port) {
			live[entry.mac] = entry
		}
	}
	if e.kind == source {
		if len(e.data) != 8 {
			return errors.New("accepted invalid source length")
		}
		mac := be.Uint64(e.data)
		if mac == 0 || mac >= 1<<48 || mac&(1<<40) != 0 {
			return errors.New("accepted invalid source MAC")
		}
		if _, found := live[mac]; (found || len(live) < 255) && canLearn(e.ingress) {
			live[mac] = macEntry{mac, e.ingress, e.now}
		}
	}
	if len(live) != len(next.change.entries) {
		return fmt.Errorf("MAC table contains %d entries, want %d", len(next.change.entries), len(live))
	}
	var last uint64
	for _, entry := range next.change.entries {
		if entry.mac <= last || live[entry.mac] != entry {
			return fmt.Errorf("unexpected or unsorted MAC entry %+v", entry)
		}
		last = entry.mac
	}
	return nil
}

// Read the elected LAN peer from the retained wire message. The path
// excludes costs, age and flags, all of which may change on a refresh.
func parentPath(b timedBridge) (uint16, uint64, uint64, uint16) {
	for _, p := range b.ports {
		if p.id == b.parent && p.present {
			return p.id, be.Uint64(p.best[5:]), be.Uint64(p.best[17:]), be.Uint16(p.best[25:])
		}
	}
	return 0, 0, 0, 0
}

func checkChange(old, next timedBridge, e event, tx []action) error {
	c := next.change
	if c.ageing != lifetime(next) || (c.until != 0) != (next.parent == 0 && c.tc) ||
		(c.until != 0 && (c.until <= e.now || c.until-e.now > 8960)) ||
		(c.retry != 0 && (next.parent == 0 || c.retry <= e.now || c.retry-e.now > helloTicks)) {
		return fmt.Errorf("inconsistent topology timers at %d", e.now)
	}
	// A notification is independent of the per-port Hold timer. Remove it
	// before matching the ordinary transmissions to their pending acks.
	n := len(tx)
	sent := n > 0 && tx[n-1].data == tcnFrame
	if old.change.retry != 0 && next.parent != 0 {
		a, rootA, peerA, portA := parentPath(old)
		b, rootB, peerB, portB := parentPath(next)
		if a == 0 || b == 0 {
			return errors.New("outstanding notification without parent information")
		}
		if (a != b || rootA != rootB || peerA != peerB || portA != portB) && !sent {
			return errors.New("outstanding TCN was not sent on the new path")
		}
	}
	if sent {
		if tx[n-1].port != next.parent || next.parent == 0 {
			return errors.New("TCN sent outside root port")
		}
		if e.now > math.MaxUint64-helloTicks || c.retry != e.now+helloTicks {
			return errors.New("TCN without a retry deadline")
		}
		tx = tx[:n-1]
	}
	tcn := e.kind == receive && len(e.data) >= 4 && slices.Equal(e.data[:2], tcnFrame[:2]) && e.data[3] == 128
	for i, p := range next.ports {
		ack := next.roles[i] == designated && (old.change.ack[i] || tcn && p.id == e.ingress)
		if len(tx) != 0 && tx[0].port == p.id {
			if tx[0].data[4] != boolByte(c.tc)|boolByte(ack)<<7 {
				return fmt.Errorf("unexpected TC/TCA flags on %04x", p.id)
			}
			ack = false
			tx = tx[1:]
		}
		if c.ack[i] != ack {
			return fmt.Errorf("unexpected pending TCA on %04x", p.id)
		}
	}
	if len(tx) != 0 {
		return errors.New("extra or unordered Configuration BPDU")
	}
	return checkEntries(old, next, e)
}
