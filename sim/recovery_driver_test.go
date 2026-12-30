// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"math"
	"testing"
)

func TestRecoveryDriver(t *testing.T) {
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
	// Compare all truth table rows, the last representable time and overflow.
	for mask := byte(0); mask < 8; mask++ {
		bits := []byte{mask & 1, (mask >> 1) & 1, mask >> 2}
		for _, start := range []uint64{0, 59, math.MaxUint64 - 7680, math.MaxUint64 - 7679, math.MaxUint64} {
			raw, err := d.call(bridge{}, event{kind: 12, now: start, data: bits})
			if start > math.MaxUint64-7680 {
				if !errors.Is(err, overflow) {
					t.Fatalf("start %d: %v", start, err)
				}
				continue
			}
			if err != nil || len(raw) != 9 || raw[0] != boolByte(mask == 7) || be.Uint64(raw[1:]) != start+7680 {
				t.Fatalf("observer %d %d: %x %v", mask, start, raw, err)
			}
		}
	}
	for _, bits := range [][]byte{nil, {1, 1}, {2, 1, 1}, {1, 2, 1}, {1, 1, 2}, {1, 1, 1, 0}} {
		if _, err := d.call(bridge{}, event{kind: 12, data: bits}); !errors.Is(err, invalid) {
			t.Fatalf("accepted %v", bits)
		}
	}
	// Stable non-proposing Designated advertisement. Live refreshes
	// interleaved with Hello must not restart either Forward Delay.
	var frame [36]byte
	copy(frame[:], initialFrame[:])
	frame[2], frame[3], frame[4] = 2, 2, 60
	b := liveBridge{rapidBridge: rapidBridge{bridge: examples()[0].g.initial[1]}}
	step := func(e event) {
		t.Helper()
		next, _, err := d.liveStep(b, e, 0)
		if err != nil {
			t.Fatalf("tick %d: %v", e.now, err)
		}
		b = next
	}
	step(event{kind: start})
	const s = 1
	for at := uint64(s); at <= s+7680; at += 512 {
		for b.deadline <= at {
			step(event{kind: advance, now: b.deadline})
			if b.gates[0].forward != (b.now == s+7680) || b.gates[0].learn != (b.now >= s+3840) {
				t.Fatalf("gate at deadline %d: %+v", b.now, b.gates[0])
			}
		}
		step(event{receive, at, 0x8001, frame[:]})
		if b.gates[0].forward != (at == s+7680) || b.gates[0].learn != (at >= s+3840) || b.roles[0] != rootPort {
			t.Fatalf("gate after refresh %d: %+v", at, b.gates[0])
		}
	}
}
