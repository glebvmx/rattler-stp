// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"strconv"

	"github.com/glebvmx/rattler-stp/observe"
)

func unicastMAC(s string) (uint64, error) {
	m, err := strconv.ParseUint(s, 16, 48)
	if err != nil || len(s) != 12 || m == 0 || m&(1<<40) != 0 {
		return 0, invalid
	}
	return m, nil
}

func (s *classicShadow) lookup(mac uint64) uint16 {
	for _, entry := range s.b.change.entries {
		if entry.mac == mac {
			return entry.port & 255
		}
	}
	return 0
}

func compareBinding(t, mac uint64, actual string, predicted uint16) error {
	p, err := strconv.ParseUint(actual, 10, 12)
	if err != nil {
		return invalid
	}
	if uint16(p) != predicted {
		return fmt.Errorf("tick %d MAC %012x Linux FDB=%d, model FDB=%d", t, mac, p, predicted)
	}
	return nil
}

// CLASSIC2 uses the topology driver's gates and dynamic table. A unicast
// may leave the other port if both gates forward and its destination is
// either unknown or learned there. A destination lookup never refreshes it.
func (s *classicShadow) pair(d *driver, out observe.Predictions, t uint64, f []string) error {
	if f[1] == "fdb" && len(f) == 4 && s.mac != 0 {
		mac, err := unicastMAC(f[2])
		if err != nil {
			return err
		}
		if s.b.now < t {
			if err := s.apply(d, out, event{kind: advance, now: t}); err != nil {
				return err
			}
		}
		return compareBinding(t, mac, f[3], s.lookup(mac))
	}
	if f[1] != "frame" || len(f) != 7 {
		return invalid
	}
	id, err := strconv.ParseUint(f[2], 16, 16)
	src, a := unicastMAC(f[3])
	dst, b := unicastMAC(f[4])
	if err != nil || a != nil || b != nil || src == dst || (f[5] != "true" && f[5] != "false") {
		return invalid
	}
	e := event{source, t, uint16(id), be.AppendUint64(nil, src)}
	if err := s.apply(d, out, e); err != nil {
		return err
	}
	s.mac = src
	deliver := s.b.gates[0].forward && s.b.gates[1].forward && s.lookup(dst) != e.ingress&255
	if deliver != (f[5] == "true") {
		return fmt.Errorf("tick %d %012x -> %012x Linux delivered=%s, model delivered=%t", t, src, dst, f[5], deliver)
	}
	return compareBinding(t, src, f[6], s.lookup(src))
}

// The short RAPID2 experiment isolates per-port flush from ageing.
// Preserve tombstones to distinguish a flushed source from an unknown one.
type rapidTable map[uint64]uint16

func (m rapidTable) flush(id uint16) {
	for mac, p := range m {
		if p == id {
			m[mac] = 0
		}
	}
}

func (m rapidTable) record(b mixedBridge, f []string) error {
	if len(f) != 4 {
		return invalid
	}
	if f[1] == "fdb" {
		mac, err := unicastMAC(f[2])
		p, ok := m[mac]
		if err != nil || !ok {
			return invalid
		}
		return compareBinding(b.now, mac, f[3], p&4095)
	}
	id, err := strconv.ParseUint(f[2], 16, 16)
	mac, bad := unicastMAC(f[3])
	if err != nil || bad != nil {
		return invalid
	}
	for i, p := range b.ports {
		if p.id == uint16(id) && b.gates[i].learn && !b.modes[i].classic {
			m[mac] = p.id
			return nil
		}
	}
	return invalid
}
