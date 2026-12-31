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
		next, tx, err := differentialMixed(d, b, e, epoch)
		if err != nil {
			t.Fatalf("event %+v with modes %+v: %v", e, b.modes, err)
		}
		return next, tx
	}
	reject := func(t *testing.T, b mixedBridge, e event, epoch uint64, want error) {
		t.Helper()
		next, tx, err := differentialMixed(d, b, e, epoch)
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

	t.Run("pendingLearning", func(t *testing.T) {
		b := initial(portMode{})
		b.id = 1
		b, _ = step(t, b, event{kind: start}, 0)
		heartbeat := auditFrame(1, 7, 2, p, 256, 8)
		for tick := uint64(0); tick < 4096; tick += 512 {
			if tick != 0 {
				b, _ = step(t, b, event{kind: advance, now: tick}, 0)
			}
			b, _ = step(t, b, event{receive, tick + 1, p, heartbeat[:]}, 0)
		}
		b, _ = step(t, b, event{kind: advance, now: 3841}, 0)
		b, tx := step(t, b, event{kind: advance, now: 4096}, 0)
		if len(tx) != 1 || tx[0].data[4] != 28 || !b.modes[0].proposed || !b.gates[0].learn || b.gates[0].forward {
			t.Fatalf("lost pending proposal %+v %v", b, tx)
		}
		ack := auditFrame(1, 0, 1, p, 0, 120)
		b, _ = step(t, b, event{receive, 4097, p, ack[:]}, 0)
		if !b.gates[0].forward || b.modes[0].proposed {
			t.Fatal("late Agreement did not complete learning")
		}
	})
	t.Run("classicAlias", func(t *testing.T) {
		b := initial(portMode{})
		b.ports = []port{{id: 0x8001, cost: 1}, {id: 0x8101, cost: 1}}
		b.modes = make([]portMode, 2)
		reject(t, b, event{kind: start}, 0, invalid)
		b.ports[1].id = 0x8102
		step(t, b, event{kind: start}, 0)
	})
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
	t.Run("downgradeTC", func(t *testing.T) {
		g := newTopology(3)
		g.connect(0, 1, 1, 1)
		g.connect(1, 2, 1, 1)
		s, err := bootLive(d, fixture{"chain", g}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.checkpoint(d, 12416); err != nil {
			t.Fatal(err)
		}
		before := mixedBridge{liveBridge: s.nodes[1], modes: make([]portMode, 2)}
		for i, c := range before.clocks {
			if c.tcUntil != 0 || !before.gates[i].forward {
				t.Fatal("expected quiet forwarding tree", before)
			}
		}
		f := mixedConfig(g.initial[0])
		next, _ := step(t, before, event{receive, s.now, p, f[:]}, 0)
		if next.root != before.root || next.cost != before.cost || next.parent != p || next.gates[0].phase != listening ||
			!next.gates[1].forward || !next.clocks[0].flush || !next.clocks[1].flush || next.clocks[1].tcUntil != s.now+1024 {
			t.Fatal("lost TC on unchanged vector downgrade", next)
		}
		_, tx := step(t, next, event{kind: advance, now: next.helloAt}, 0)
		if len(tx) != 1 || tx[0].port != 0x8002 || tx[0].data[4] != 61 {
			t.Fatal("missing downstream TC", tx)
		}
	})
	t.Run("badEcho", func(t *testing.T) {
		f := offer
		f[4] = 120
		be.PutUint16(f[31:], 511)
		b, _ := step(t, initial(portMode{edge: true}), event{}, 0)
		reject(t, b, event{receive, 1, p, f[:]}, 0, invalid)
		reject(t, classic, event{receive, 2, p, f[:]}, 0, invalid)
		b, _ = step(t, classic, event{kind: advance, now: 512}, 0)
		b, _ = step(t, b, event{kind: advance, now: 769}, 0)
		reject(t, b, event{receive, 770, p, f[:]}, 0, invalid)
	})
	t.Run("suppressedProbe", func(t *testing.T) {
		const q = 0x8002
		var b mixedBridge
		b.bridge = examples()[2].g.initial[1]
		b, _ = step(t, b, event{}, 0)
		f := offer
		f[4] = 12
		b, tx := step(t, b, event{receive, 1, p, f[:]}, 0)
		if len(tx) != 2 || tx[1].port != q || tx[1].data[4]&254 != 14 || !b.modes[1].proposed {
			t.Fatal("missing first proposal", tx)
		}
		echo := tx[1].data
		echo[4] = 120
		be.PutUint16(f[27:], 4864)
		b, _ = step(t, b, event{receive, 2, p, f[:]}, 0)
		b, tx = step(t, b, event{mcheck, 3, q, nil}, 0)
		if len(tx) != 0 || b.clocks[1].epoch != 2 || b.modes[1].proposed {
			t.Fatal("suppressed proposal retained across mcheck", b, tx)
		}
		reject(t, b, event{receive, 4, q, echo}, 0, invalid)
		b, _ = step(t, b, event{receive, 4, q, echo}, 2)
		if b.gates[1].phase != blocking || b.clocks[1].expires != 0 {
			t.Fatal("old echo opened new epoch", b)
		}
		be.PutUint16(f[27:], 0)
		b, _ = step(t, b, event{receive, 5, p, f[:]}, 0)
		b, tx = step(t, b, event{mcheck, 6, q, nil}, 0)
		if len(tx) != 1 || tx[0].port != q || tx[0].data[4]&254 != 14 || b.clocks[1].epoch != 4 || !b.modes[1].proposed {
			t.Fatal("failed to rearm on actual probe", b, tx)
		}
		echo = tx[0].data
		echo[4] = 120
		b, _ = step(t, b, event{receive, 7, q, echo}, 4)
		if !b.gates[1].forward || b.modes[1].proposed {
			t.Fatal("missing opening on valid echo", b)
		}
	})
	t.Run("mcheck", func(t *testing.T) {
		b, tx := step(t, classic, event{mcheck, 2, p, nil}, 0)
		if b.modes[0] != (portMode{proposed: true}) || b.gates[0].phase != blocking || b.root != b.id || b.ports[0].present || b.clocks[0].epoch != 2 || len(tx) != 1 || tx[0].data[4]&254 != 14 {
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
		b, tx = step(t, b, event{receive, 1, p, f}, 0)
		if b.modes[0].edge || b.gates[0].forward || !b.clocks[0].flush || len(tx) != 0 {
			t.Fatal("unsolicited echo carried edge permissions into rapid mode", b)
		}
		b, tx = step(t, b, event{receive, 2, p, f}, 0)
		if b.modes[0].proposed || b.gates[0].phase != blocking || b.clocks[0].expires != 0 || len(tx) != 0 {
			t.Fatal("duplicate unsolicited echo granted a lease", b)
		}
		b, tx = step(t, b, event{kind: advance, now: 512}, 0)
		if !b.modes[0].proposed || len(tx) != 1 || tx[0].data[4]&254 != 14 {
			t.Fatal("missing proposal", b, tx)
		}
		b, _ = step(t, b, event{receive, 513, p, f}, 0)
		if !b.gates[0].forward || b.modes[0].proposed {
			t.Fatal("failed to consume the proposal", b)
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

func TestMixedDownstream(t *testing.T) {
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
	var b mixedBridge
	b.id = 1
	if _, _, err := differentialMixed(d, b, event{}, 0); err != nil {
		t.Fatal(err)
	}
	const p = 0x8001
	b.ports = []port{{id: p, cost: 4}}
	worse := mixedConfig(bridge{id: 2, ports: b.ports})
	// Repeat classic Config through both delay boundaries. A silent legacy
	// peer eventually expires even though this bridge remains Designated.
	for _, e := range []event{{}, {receive, 1, p, worse[:]}} {
		b, _, err = differentialMixed(d, b, e, 0)
		if err != nil {
			t.Fatal(err)
		}
	}
	for tick := uint64(512); tick <= 8192; tick += 512 {
		for b.deadline < tick {
			b, _, err = differentialMixed(d, b, event{kind: advance, now: b.deadline}, 0)
			if err != nil {
				t.Fatal(err)
			}
		}
		var tx []mixedAction
		b, tx, err = differentialMixed(d, b, event{kind: advance, now: tick}, 0)
		if err != nil || len(tx) != 1 || len(tx[0].data) != 35 || be.Uint32(tx[0].data) != 0 || b.roles[0] != designated {
			t.Fatalf("classic Hello at %d: %+v %v", tick, tx, err)
		}
		if b.deadline == tick+1 {
			b, _, err = differentialMixed(d, b, event{kind: advance, now: b.deadline}, 0)
			if err != nil {
				t.Fatal(err)
			}
		}
		b, _, err = differentialMixed(d, b, event{receive, tick + 1, p, worse[:]}, 0)
		if err != nil {
			t.Fatal(err)
		}
	}
	if !b.gates[0].forward {
		t.Fatal("classic downstream never opened")
	}
	end := b.clocks[0].expires
	for b.now < end {
		b, _, err = differentialMixed(d, b, event{kind: advance, now: b.deadline}, 0)
		if err != nil {
			t.Fatal(err)
		}
	}
	if b.gates[0].learn || !b.clocks[0].flush {
		t.Fatal("silent classic neighbor retained forwarding")
	}
}
