// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"math"
	"reflect"
	"testing"
)

func TestLiveDriver(t *testing.T) {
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
	root := liveBridge{rapidBridge: rapidBridge{bridge: examples()[0].g.initial[0]}}
	child := liveBridge{rapidBridge: rapidBridge{bridge: examples()[0].g.initial[1]}}
	apply := func(t *testing.T, b liveBridge, e event, epoch uint64) (liveBridge, []rapidAction) {
		t.Helper()
		next, tx, err := differentialStep(d, b, e, epoch)
		if err != nil {
			t.Fatalf("%+v: %v", e, err)
		}
		return next, tx
	}
	reject := func(t *testing.T, b liveBridge, e event, epoch uint64, want error) {
		t.Helper()
		next, tx, err := differentialStep(d, b, e, epoch)
		if !errors.Is(err, want) || len(tx) != 0 || !reflect.DeepEqual(b, next) {
			t.Fatalf("%+v: expected atomic %v, got %+v %v %v", e, want, next, tx, err)
		}
	}
	a, tx := apply(t, root, event{}, 0)
	b, _ := apply(t, child, event{}, 0)
	if len(tx) != 1 || tx[0].data[4] != 14 || a.deadline != 512 || a.gates[0].phase != blocking {
		t.Fatalf("cold port %+v, %+v", a, tx)
	}
	offer := tx[0].data
	t.Run("handshake", func(t *testing.T) {
		c, reply := apply(t, b, event{receive, 1, p, offer[:]}, 0)
		if !c.gates[0].forward || !c.clocks[0].flush || c.clocks[0].tcUntil != 1025 || c.clocks[0].expires != 1537 || len(reply) != 1 || reply[0].data[4] != 121 {
			t.Fatalf("proposal %+v, %+v", c, reply)
		}
		other := reply[0].data
		other[24] ^= 1
		wait, _ := apply(t, a, event{receive, 2, p, other[:]}, 0)
		if wait.gates[0].forward || wait.clocks[0] != (livePort{}) {
			t.Fatalf("accepted mismatched echo %+v", wait)
		}
		up, _ := apply(t, wait, event{receive, 3, p, reply[0].data[:]}, 0)
		if !up.gates[0].forward || up.ports[0].present || !up.clocks[0].flush {
			t.Fatalf("agreement %+v", up)
		}
		up, wave := apply(t, up, event{kind: advance, now: 512}, 0)
		if len(wave) != 1 || wave[0].data[4] != 61 || up.clocks[0].flush {
			t.Fatalf("TC %+v %+v", up, wave)
		}
		up, _ = apply(t, up, event{kind: advance, now: 1024}, 0)
		if up.deadline != 1027 {
			t.Fatal(up)
		}
		up, _ = apply(t, up, event{kind: advance, now: 1027}, 0)
		if up.clocks[0].tcUntil != 0 || !up.gates[0].forward {
			t.Fatal(up)
		}
	})
	t.Run("age", func(t *testing.T) {
		f := offer
		be.PutUint16(f[27:], 5119)
		c, _ := apply(t, b, event{receive, 4, p, f[:]}, 0)
		if c.deadline != 5 || c.root != a.id {
			t.Fatal(c)
		}
		reject(t, c, event{receive, 5, p, offer[:]}, 0, invalid)
		reject(t, c, event{kind: advance, now: 6}, 0, invalid)
		c, _ = apply(t, c, event{kind: advance, now: 5}, 0)
		if c.root != b.id || c.ports[0].present || c.gates[0].phase != blocking || !c.clocks[0].flush {
			t.Fatal(c)
		}
		be.PutUint16(f[27:], 5120)
		reject(t, c, event{receive, 5, p, f[:]}, 0, invalid)
		reject(t, c, event{receive, 4, p, offer[:]}, 0, invalid)
		reject(t, c, event{receive, 5, p, initialFrame[:]}, 0, invalid)
	})
	t.Run("epoch", func(t *testing.T) {
		down, _ := apply(t, b, event{disable, 2, p, nil}, 0)
		reject(t, down, event{receive, 2, p, offer[:]}, 1, invalid)
		again, _ := apply(t, down, event{enable, 3, p, nil}, 0)
		reject(t, again, event{receive, 4, p, offer[:]}, 0, invalid)
		up, _ := apply(t, again, event{receive, 4, p, offer[:]}, 2)
		if !up.gates[0].forward || up.clocks[0].epoch != 2 {
			t.Fatal(up)
		}
	})
	t.Run("overflow", func(t *testing.T) {
		reject(t, root, event{kind: start, now: math.MaxUint64 - 511}, 0, overflow)
		late, _ := apply(t, child, event{kind: start, now: math.MaxUint64 - 512}, 0)
		reject(t, late, event{receive, late.now, p, offer[:]}, 0, overflow)
		reject(t, late, event{kind: advance, now: math.MaxUint64}, 0, overflow)
		f := offer
		be.PutUint32(f[13:], math.MaxUint32)
		reject(t, b, event{receive, 1, p, f[:]}, 0, overflow)
		exhausted := b
		exhausted.clocks = []livePort{{epoch: math.MaxUint64}}
		reject(t, exhausted, event{disable, 1, p, nil}, 0, overflow)
	})
}
