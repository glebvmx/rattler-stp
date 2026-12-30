// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"math"
	"reflect"
	"slices"
	"testing"
)

func TestFSMWire(t *testing.T) {
	in := newFSM(examples()[0].g.initial[0])
	want := newFSM(in.bridge)
	want.started, want.now, want.helloAt, want.due = true, 9, 521, 265
	want.timers[0].hold = 265
	want.root, want.roles = want.id, []byte{designated}
	want.gates[0] = portGate{phase: listening, since: 9, due: 3849}

	// A timed state, one gate record, two level actions and the usual
	// deadline, election and transmission fields.
	base := want
	base.gates = nil
	raw := base.appendTimedState(nil)
	offset := len(raw)
	raw = append(raw, 2, 0, 0, 0, 0, 0, 0, 0, 9, 0, 0, 0, 0, 0, 0, 15, 9)
	if !bytes.Equal(raw, want.appendTimedState(nil)) {
		t.Fatal("incorrect gate encoding")
	}
	raw = append(raw, 0, 0)
	raw = be.AppendUint64(raw, 265)
	raw = be.AppendUint64(raw, want.id)
	raw = append(raw, 0, 0, 0, 0, 0, 0, designated, 1, 0x80, 1)
	raw = append(raw, initialFrame[:]...)
	got, tx, err := parseTimed(in, raw)
	if err != nil || !reflect.DeepEqual(got, want) || !slices.Equal(tx, []action{{0x8001, initialFrame}}) {
		t.Fatalf("parsed %+v, tx %v, error %v", got, tx, err)
	}
	for cut := range len(raw) {
		if _, _, err := parseTimed(in, raw[:cut]); err == nil {
			t.Fatalf("accepted %d-byte prefix", cut)
		}
	}
	for _, pos := range []int{offset, offset + 17, offset + 18} {
		bad := bytes.Clone(raw)
		bad[pos] = 5
		if _, _, err := parseTimed(in, bad); err == nil {
			t.Fatalf("accepted invalid field at %d", pos)
		}
	}
	e := event{kind: start, now: 9}
	if err := checkGates(in, got, e, tx); err != nil {
		t.Fatal(err)
	}
	got.gates[0].forward = true
	if checkGates(in, got, e, tx) == nil {
		t.Fatal("accepted early forwarding action")
	}
	if bytes.Equal(got.appendObserved(nil), want.appendObserved(nil)) || !bytes.Equal(got.appendTimedState(nil), want.appendTimedState(nil)) {
		t.Fatal("level actions belong only to observations")
	}
}

func TestFSMOracle(t *testing.T) {
	g := examples()[0].g
	s := timedNetwork{nodes: []timedBridge{newFSM(g.initial[0]), newFSM(g.initial[1])}}
	for i := range s.nodes {
		s.nodes[i].root = g.initial[0].id
		s.nodes[i].gates[0] = portGate{phase: forwarding, learn: true, forward: true}
	}
	s.nodes[0].roles, s.nodes[1].roles = []byte{designated}, []byte{rootPort}
	s.nodes[1].parent, s.nodes[1].cost = 0x8001, 3
	if err := s.stable(g, true); err != nil {
		t.Fatal(err)
	}
	s.nodes[1].gates[0].forward = false
	if s.stable(g, true) == nil || s.stable(g, false) != nil {
		t.Fatal("missing action failed to distinguish forwarding and role graphs")
	}
}

func TestFSMDriver(t *testing.T) {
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
	const p, q = 0x8001, 0x8002
	pair := newFSM(examples()[0].g.initial[1])
	two := newFSM(examples()[2].g.initial[1])

	apply := func(t *testing.T, b timedBridge, e event) (timedBridge, []action) {
		t.Helper()
		next, tx, err := d.timed(b, e)
		if err != nil {
			t.Fatalf("event %+v at tick %d, due %d: %v", e, b.now, b.due, err)
		}
		if err := checkClock(next, e.now); err != nil {
			t.Fatal(err)
		}
		return next, tx
	}
	reject := func(t *testing.T, b timedBridge, e event, want error) {
		t.Helper()
		next, tx, err := d.timed(b, e)
		if !errors.Is(err, want) || len(tx) != 0 || !reflect.DeepEqual(next, b) {
			t.Fatalf("expected %v without transition for %+v, got %+v, tx %v, error %v", want, e, next, tx, err)
		}
	}
	through := func(t *testing.T, b timedBridge, tick uint64) timedBridge {
		t.Helper()
		for b.due != 0 && b.due <= tick {
			b, _ = apply(t, b, event{kind: advance, now: b.due})
		}
		return b
	}

	t.Run("deadlines", func(t *testing.T) {
		b, tx := apply(t, pair, event{kind: start})
		if len(tx) != 1 || b.gates[0] != (portGate{phase: listening, due: 3840}) {
			t.Fatalf("start %+v tx %v", b, tx)
		}
		b, _ = apply(t, b, event{receive, 1, p, initialFrame[:]})
		b = through(t, b, 3839)
		b, _ = apply(t, b, event{kind: advance, now: 3839})
		if b.due != 3840 || b.gates[0].phase != listening {
			t.Fatalf("listening %+v", b)
		}
		reject(t, b, event{receive, 3840, p, initialFrame[:]}, invalid)
		reject(t, b, event{disable, 3840, p, nil}, invalid)
		reject(t, b, event{kind: advance, now: 3841}, invalid)
		b = through(t, b, 3840)
		b, _ = apply(t, b, event{receive, 3840, p, initialFrame[:]})
		b, _ = apply(t, b, event{kind: advance, now: 7679})
		if b.due != 7680 || b.gates[0] != (portGate{phase: learning, since: 3840, due: 7680, learn: true}) {
			t.Fatalf("learning %+v", b)
		}
		b = through(t, b, 7680)
		if b.gates[0] != (portGate{phase: forwarding, learn: true, forward: true}) {
			t.Fatalf("forwarding %+v", b)
		}
	})

	t.Run("admin", func(t *testing.T) {
		config := newFSM(two.bridge)
		config.gates[1].phase = disabled
		reject(t, config, event{enable, 0, q, nil}, invalid)
		b, tx := apply(t, config, event{kind: start})
		if len(tx) != 1 || tx[0].port != p || b.gates[1].phase != disabled {
			t.Fatalf("disabled port at start %+v tx %v", b, tx)
		}
		for _, e := range []event{
			{disable, 1, 0, nil}, {disable, 1, q, nil}, {enable, 1, p, nil},
			{enable, 1, 0x8003, nil}, {enable, 1, q, []byte{1}}, {receive, 1, q, initialFrame[:]},
		} {
			reject(t, b, e, invalid)
		}
		b, tx = apply(t, b, event{enable, 2, q, nil})
		if len(tx) != 1 || tx[0].port != q || b.gates[1] != (portGate{phase: listening, since: 2, due: 3842}) {
			t.Fatalf("enable %+v tx %v", b, tx)
		}
		b, _ = apply(t, b, event{receive, 3, p, initialFrame[:]})
		if !b.timers[1].pending {
			t.Fatal("missing held transmission")
		}
		b, _ = apply(t, b, event{disable, 4, q, nil})
		b, _ = apply(t, b, event{disable, 5, p, nil})
		b, tx = apply(t, b, event{kind: advance, now: 517})
		if b.root != b.id || b.parent != 0 || len(tx) != 0 || !slices.Equal(b.gates, []portGate{{}, {}}) {
			t.Fatalf("disabled bridge %+v tx %v", b, tx)
		}
	})

	t.Run("backup", func(t *testing.T) {
		b, _ := apply(t, two, event{kind: start})
		b = through(t, b, 7680)
		b, _ = apply(t, b, event{receive, 7681, p, initialFrame[:]})
		b, _ = apply(t, b, event{receive, 7681, q, initialFrame[:]})
		if b.parent != p || !b.gates[0].forward || b.gates[1].phase != blocking {
			t.Fatalf("immediate block %+v", b)
		}
		b, _ = apply(t, b, event{disable, 7682, p, nil})
		if b.parent != q || b.gates[0].phase != disabled || b.gates[1].phase != listening || b.gates[1].since != 7682 {
			t.Fatalf("promotion %+v", b)
		}
		b = through(t, b, 11522)
		b, _ = apply(t, b, event{receive, 11522, q, initialFrame[:]})
		b = through(t, b, 15362)
		if !b.gates[1].forward {
			t.Fatalf("backup failed to forward %+v", b)
		}
		b, _ = apply(t, b, event{enable, 15363, p, nil})
		b, _ = apply(t, b, event{receive, 15364, p, initialFrame[:]})
		if b.parent != p || b.gates[0].phase != listening || b.gates[0].since != 15363 || b.gates[1].phase != blocking {
			t.Fatalf("restored primary %+v", b)
		}
	})

	short := initialFrame
	be.PutUint16(short[29:], 1536)
	be.PutUint16(short[31:], 256)
	be.PutUint16(short[33:], 1024)
	t.Run("retime", func(t *testing.T) {
		b, _ := apply(t, pair, event{kind: start})
		b, _ = apply(t, b, event{receive, 1, p, initialFrame[:]})
		b = through(t, b, 2100)
		// More than two short intervals elapsed. Only Listening can finish now.
		b, _ = apply(t, b, event{receive, 2100, p, short[:]})
		if b.gates[0] != (portGate{phase: learning, since: 2100, due: 3124, learn: true}) {
			t.Fatalf("shortened listening %+v", b)
		}
		b, _ = apply(t, b, event{receive, 3000, p, initialFrame[:]})
		if b.due != 5940 || b.gates[0].since != 2100 {
			t.Fatalf("extended learning %+v", b)
		}
		b, _ = apply(t, b, event{receive, 3123, p, short[:]})
		if b.due != 3124 || b.gates[0].forward {
			t.Fatalf("shortened learning %+v", b)
		}
		b = through(t, b, 3124)
		if !b.gates[0].forward {
			t.Fatalf("retimed forwarding %+v", b)
		}
	})

	t.Run("expiry_at_deadline", func(t *testing.T) {
		// The root record expires exactly at the listening deadline.
		// Re-election restores the longer local delay before maturity.
		b, _ := apply(t, pair, event{kind: start})
		f := short
		be.PutUint16(f[27:], 513)
		b, _ = apply(t, b, event{receive, 1, p, f[:]})
		if b.timers[0].expires != 1024 || b.gates[0].due != 1024 {
			t.Fatalf("expected simultaneous deadlines %+v", b)
		}
		b = through(t, b, 1024)
		if b.root != b.id || b.gates[0] != (portGate{phase: listening, due: 3840}) {
			t.Fatalf("used stale delay %+v", b)
		}
	})

	t.Run("invalid", func(t *testing.T) {
		for _, bad := range []portGate{{phase: 5}, {phase: forwarding}, {phase: listening, due: 3840}, {phase: blocking, since: 1}} {
			config := newFSM(pair.bridge)
			config.gates[0] = bad
			reject(t, config, event{kind: start}, invalid)
		}
		b, _ := apply(t, pair, event{kind: start})
		for _, bad := range []portGate{{phase: disabled}, {phase: blocking}, {phase: listening, due: 0}, {phase: listening, due: 3841}, {phase: learning, since: 1, due: 3841}, {phase: forwarding, due: 3840}} {
			b.gates[0] = bad
			reject(t, b, event{kind: advance, now: 1}, invalid)
		}
	})

	t.Run("overflow", func(t *testing.T) {
		const end = uint64(math.MaxUint64)
		// Hello and Hold still fit. Only the phase deadline would wrap.
		reject(t, pair, event{kind: start, now: end - 3839}, overflow)
		b, _ := apply(t, pair, event{kind: start, now: end - 3840})
		if b.gates[0].due != end {
			t.Fatal("lost last representable phase deadline")
		}
		config := newFSM(pair.bridge)
		config.gates[0].phase = disabled
		b, _ = apply(t, config, event{kind: start, now: end - 512})
		reject(t, b, event{enable, b.now, p, nil}, overflow)
		b, _ = apply(t, pair, event{kind: start, now: end - 7000})
		b = through(t, b, end-3161)
		reject(t, b, event{kind: advance, now: end - 3160}, overflow)
		long := short
		be.PutUint16(long[33:], 7680)
		b, _ = apply(t, pair, event{kind: start, now: end - 5000})
		reject(t, b, event{receive, end - 4999, p, long[:]}, overflow)
	})
}
