// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"math"
	"reflect"
	"testing"
)

func TestMixedDriver(t *testing.T) {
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
	const p = 0x8001
	initial := func(m portMode) mixedBridge {
		v := mixedBridge{modes: []portMode{m}}
		v.bridge = examples()[0].g.initial[1]
		return v
	}
	step := func(t *testing.T, b mixedBridge, e event, epoch uint64) (mixedBridge, []mixedAction) {
		t.Helper()
		next, tx, err := d.mixedStep(b, e, epoch)
		if err != nil {
			t.Fatalf("event %+v with modes %+v: %v", e, b.modes, err)
		}
		return next, tx
	}
	reject := func(t *testing.T, b mixedBridge, e event, epoch uint64, want error) {
		t.Helper()
		next, tx, err := d.mixedStep(b, e, epoch)
		if !errors.Is(err, want) || len(tx) != 0 || !reflect.DeepEqual(b, next) {
			t.Fatalf("%+v: expected atomic %v, got %+v %v %v", e, want, next, tx, err)
		}
	}
	var offer [36]byte
	copy(offer[:], initialFrame[:])
	offer[2], offer[3], offer[4] = 2, 2, 14
	normal, _ := step(t, initial(portMode{}), event{}, 0)
	classic, _ := step(t, normal, event{receive, 1, p, initialFrame[:]}, 0)
	if classic.modes[0] != (portMode{classic: true, until: 769}) || classic.gates[0].phase != listening {
		t.Fatal(classic)
	}

	t.Run("hold", func(t *testing.T) {
		wait, _ := step(t, classic, event{kind: advance, now: 512}, 0)
		wait, tx := step(t, wait, event{receive, 768, p, offer[:]}, 0)
		if wait.deadline != 769 || !wait.modes[0].classic || wait.gates[0].forward || len(tx) != 0 {
			t.Fatalf("changed within hold %+v %+v", wait, tx)
		}
		reject(t, wait, event{receive, 769, p, offer[:]}, 0, invalid)
		wait, _ = step(t, wait, event{kind: advance, now: 769}, 0)
		if !wait.modes[0].classic || wait.modes[0].until != 0 {
			t.Fatal(wait)
		}
		up, tx := step(t, wait, event{receive, 769, p, offer[:]}, 0)
		if up.modes[0] != (portMode{}) || !up.gates[0].forward || len(tx) != 1 || len(tx[0].data) != 36 || tx[0].data[4]&254 != 120 {
			t.Fatalf("rapid handshake %+v %+v", up, tx)
		}
	})
	t.Run("mcheck", func(t *testing.T) {
		b, tx := step(t, classic, event{mcheck, 2, p, nil}, 0)
		if b.modes[0] != (portMode{}) || b.gates[0].phase != blocking || b.root != b.id || b.ports[0].present || b.clocks[0].epoch != 2 || len(tx) != 1 || tx[0].data[4]&254 != 14 {
			t.Fatalf("missing fresh probe %+v %+v", b, tx)
		}
		reject(t, b, event{receive, 2, p, offer[:]}, 0, invalid)
		up, _ := step(t, b, event{receive, 3, p, offer[:]}, 2)
		if !up.gates[0].forward {
			t.Fatal(up)
		}
		back, _ := step(t, up, event{receive, 4, p, initialFrame[:]}, 2)
		if !back.modes[0].classic || back.gates[0].phase != listening || !back.clocks[0].flush {
			t.Fatal(back)
		}
	})
	t.Run("edge", func(t *testing.T) {
		b, tx := step(t, initial(portMode{edge: true}), event{}, 0)
		if !b.gates[0].forward || len(tx) != 1 || tx[0].data[4] != 60 {
			t.Fatal(b, tx)
		}
		for tick := uint64(512); tick <= 2048; tick += 512 {
			b, _ = step(t, b, event{kind: advance, now: tick}, 0)
			if !b.gates[0].forward {
				t.Fatal(b)
			}
		}
		b, _ = step(t, b, event{receive, 2050, p, initialFrame[:]}, 0)
		if b.modes[0].edge || !b.modes[0].classic || b.gates[0].forward || !b.clocks[0].flush {
			t.Fatal(b)
		}
	})
	t.Run("unsolicited", func(t *testing.T) {
		b, tx := step(t, initial(portMode{edge: true}), event{}, 0)
		f := tx[0].data
		f[4] = 120
		b, _ = step(t, b, event{receive, 1, p, f}, 0)
		if b.modes[0].edge || b.gates[0].forward || !b.clocks[0].flush {
			t.Fatal("unsolicited echo carried edge permissions into rapid mode", b)
		}
	})
	t.Run("guard", func(t *testing.T) {
		for _, wire := range [][]byte{initialFrame[:], offer[:], {0, 0, 0, 128}} {
			b, _ := step(t, initial(portMode{edge: true, guard: true}), event{}, 0)
			reject(t, b, event{resetGuard, 1, p, nil}, 0, invalid)
			down, tx := step(t, b, event{receive, 1, p, wire}, 0)
			if !down.modes[0].tripped || down.gates[0].phase != disabled || len(tx) != 0 || !down.clocks[0].flush || down.root != down.id {
				t.Fatal(down, tx)
			}
			down, _ = step(t, down, event{kind: advance, now: 512}, 0)
			reject(t, down, event{enable, 513, p, nil}, 0, invalid)
			reject(t, down, event{mcheck, 513, p, nil}, 0, invalid)
			up, _ := step(t, down, event{resetGuard, 513, p, nil}, 0)
			if up.modes[0] != (portMode{edge: true, guard: true}) || !up.gates[0].forward || up.clocks[0].epoch != 2 {
				t.Fatal(up)
			}
			reject(t, up, event{receive, 514, p, wire}, 0, invalid)
		}
	})
	t.Run("invalid", func(t *testing.T) {
		reject(t, initial(portMode{guard: true}), event{}, 0, invalid)
		reject(t, normal, event{receive, 1, p, append(initialFrame[:], 0)}, 0, invalid)
		bad := initialFrame
		bad[2] = 1
		reject(t, normal, event{receive, 1, p, bad[:]}, 0, invalid)
		bad = initialFrame
		bad[4] = 2
		reject(t, normal, event{receive, 1, p, bad[:]}, 0, invalid)
		late, _ := step(t, initial(portMode{}), event{kind: start, now: math.MaxUint64 - 512}, 0)
		reject(t, late, event{receive, late.now, p, initialFrame[:]}, 0, overflow)
	})
}
