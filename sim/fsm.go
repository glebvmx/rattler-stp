// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"math"
)

const (
	disabled byte = iota
	blocking
	listening
	learning
	forwarding
)

var phaseName = [...]string{"disabled", "blocking", "listening", "learning", "forwarding"}

type portGate struct {
	phase      byte
	since, due uint64
	// Observed level actions. The request only contains the first three fields.
	learn, forward bool
}

func newFSM(b bridge) timedBridge {
	s := newTimed(b)
	s.gates = make([]portGate, len(b.ports))
	for i := range s.gates {
		s.gates[i].phase = blocking
	}
	return s
}

// Check a successful step independently, without generating any Rattler inputs.
// Eligibility follows the newly elected role. Remaining eligible preserves
// elapsed time even across Root/Designated changes. An overdue phase can
// finish on a profile update, but the next phase starts at the update tick.
func checkGates(old, next timedBridge, e event, tx []action) error {
	delay := uint64(next.delay)
	for i, prev := range old.gates {
		id, role, got := old.ports[i].id, next.roles[i], next.gates[i]
		if role > designated || (role == rootPort) != (id == next.parent) || prev.since > e.now {
			return fmt.Errorf("invalid role or phase clock on %04x", id)
		}
		on := prev.phase != disabled
		if e.ingress == id && (e.kind == enable || e.kind == disable) {
			on = e.kind == enable
		}
		phase, since := prev.phase, prev.since
		switch {
		case !on:
			if role != blocked || next.ports[i].present || next.timers[i] != (portTimer{}) {
				return fmt.Errorf("disabled port %04x retained role or control state", id)
			}
			phase = disabled
		case role == blocked:
			phase = blocking
		case phase == disabled || phase == blocking:
			phase, since = listening, e.now
		case (phase == listening || phase == learning) && e.now-since >= delay:
			phase, since = phase+1, e.now
		}
		want := portGate{phase: phase, learn: phase == learning || phase == forwarding, forward: phase == forwarding}
		if phase == listening || phase == learning {
			if since > math.MaxUint64-delay {
				return fmt.Errorf("unrepresentable phase deadline accepted on %04x", id)
			}
			want.since, want.due = since, since+delay
		}
		if got != want {
			return fmt.Errorf("port %04x at %d from %+v with role %d and delay %d: got %+v, want %+v", id, e.now, prev, role, delay, got, want)
		}
	}
	// BPDUs are control traffic, including while Listening or Learning.
	for _, a := range tx {
		if next.change != nil && a.data == tcnFrame {
			if a.port != next.parent || a.port == 0 {
				return fmt.Errorf("TCN on non-root port %04x", a.port)
			}
			continue
		}
		found := false
		for i, p := range next.ports {
			if p.id == a.port && next.roles[i] == designated {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("transmission through non-designated port %04x", a.port)
		}
	}
	return nil
}
