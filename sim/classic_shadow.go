// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"strconv"

	"github.com/glebvmx/rattler-stp/observe"
)

// The single-port experiment uses the classic topology driver. Unlike the
// migration profile, this driver actually maintains a MAC table.
type classicShadow struct {
	b       timedBridge
	pending bool
	mac     uint64
	steps   int
}

func (s *classicShadow) apply(d *driver, out observe.Predictions, e event) error {
	s.steps++
	if s.steps > 100000 {
		return fmt.Errorf("event limit")
	}
	b, tx, err := d.timed(s.b, e)
	if err != nil {
		return err
	}
	s.b = b
	g := b.gates[0]
	if err := out.PredictPort(e.now, b.ports[0].id, b.roles[0], g.phase, g.learn, g.forward); err != nil {
		return err
	}
	for _, a := range tx {
		if err := out.PredictTX(e.now, a.port, a.data[:]); err != nil {
			return err
		}
	}
	return nil
}

func (s *classicShadow) record(d *driver, out observe.Predictions, f []string) error {
	t, err := strconv.ParseUint(f[0], 10, 64)
	if err != nil || t < s.b.now {
		return invalid
	}
	for s.b.due != 0 && s.b.due <= t {
		if err := s.apply(d, out, event{kind: advance, now: s.b.due}); err != nil {
			return err
		}
	}
	p := s.b.ports[0].id
	if !s.pending {
		e := event{now: t, ingress: p}
		switch {
		case f[1] == "source" && len(f) == 3 && len(f[2]) == 12:
			mac, err := strconv.ParseUint(f[2], 16, 48)
			if err != nil {
				return invalid
			}
			s.mac = mac
			e.kind, e.data = source, be.AppendUint64(nil, mac)
		case f[1] == "down" && len(f) == 2 && s.mac != 0:
			e.kind = disable
		default:
			return invalid
		}
		s.pending = true
		return s.apply(d, out, e)
	}
	if f[1] != "sample" || len(f) != 5 || len(f[3]) != 12 {
		return invalid
	}
	state, a := strconv.ParseUint(f[2], 10, 8)
	mac, b := strconv.ParseUint(f[3], 16, 48)
	port, c := strconv.ParseUint(f[4], 10, 12)
	// Linux BR_STATE_* numbering differs from the simulator's phases.
	phases := [...]byte{disabled, listening, learning, forwarding, blocking}
	if a != nil || b != nil || c != nil || mac != s.mac || state >= uint64(len(phases)) {
		return invalid
	}
	if t > s.b.now {
		if err := s.apply(d, out, event{kind: advance, now: t}); err != nil {
			return err
		}
	}
	var predicted uint16
	for _, entry := range s.b.change.entries {
		if entry.mac == mac {
			predicted = entry.port & 255 // classic Port ID has eight priority bits
		}
	}
	phase := s.b.gates[0].phase
	if phases[state] != phase || port != uint64(predicted) {
		return fmt.Errorf("tick %d MAC %012x Linux phase=%s FDB=%d, model phase=%s FDB=%d", t, mac, phaseName[phases[state]], port, phaseName[phase], predicted)
	}
	s.pending = false
	return nil
}
