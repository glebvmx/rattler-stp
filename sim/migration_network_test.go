// SPDX-License-Identifier: Apache-2.0

package main

import (
	"math"
	"testing"
)

func TestMixedChain(t *testing.T) {
	if mixedConfig(examples()[0].g.initial[0]) != initialFrame {
		t.Fatal("classic source differs from the reference Configuration BPDU")
	}
	if runMixed(nil, -1, 0) == nil || runMixed(nil, 2, math.MaxUint64) == nil {
		t.Fatal("accepted negative count or wrapping seed range")
	}
	// Exercise the observer with the classic ingress in both positions.
	for p := range 2 {
		s := mixedChain{legacy: endpoint{1, p}, first: 1, last: 513}
		b := mixedBridge{modes: make([]portMode, 2)}
		b.bridge = examples()[2].g.initial[1]
		b.now = s.last
		b.gates = make([]portGate, 2)
		b.roles = make([]byte, 2)
		b.gates[p] = portGate{phase: listening, since: 1, due: 3841}
		b.modes[p] = portMode{classic: true, until: 1281}
		b.roles[p] = rootPort
		b.ports[p].present = true
		b.ports[p].best[4] = 12
		if err := s.observe(1, b); err != nil {
			t.Fatal(err)
		}
		b.gates[p].due += helloTicks
		if err := s.observe(1, b); err == nil {
			t.Fatal("refresh restarted the delay undetected")
		}
		b.gates[p] = portGate{phase: forwarding, learn: true, forward: true}
		if err := s.observe(1, b); err == nil {
			t.Fatal("early forwarding went undetected")
		}
	}
}

func TestMixedNetworks(t *testing.T) {
	if testing.Short() {
		t.Skip("integration requires STP_DRIVER")
	}
	d, err := openDriver()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.close(); err != nil {
			t.Error(err)
		}
	})
	if err := runMixed(d, 1000, 1); err != nil {
		t.Fatal(err)
	}
}
