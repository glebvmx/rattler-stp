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

func TestTimedWire(t *testing.T) {
	input := newTimed(examples()[0].g.initial[0])
	want := newTimed(input.bridge)
	want.started, want.now, want.helloAt, want.due = true, 9, 521, 265
	want.timers[0].hold = 265
	want.root, want.roles = want.id, []byte{designated}
	raw := input.appendState(nil)
	raw = append(raw, 1)
	raw = be.AppendUint64(raw, 9)
	raw = be.AppendUint64(raw, 521)
	raw = append(raw, 0x14, 0, 2, 0, 0x0f, 0)
	raw = be.AppendUint64(raw, 0)
	raw = be.AppendUint64(raw, 265)
	raw = append(raw, 0)
	if !bytes.Equal(want.appendTimedState(nil), raw) {
		t.Fatal("inconsistent timer encoding")
	}
	raw = be.AppendUint64(raw, 265)
	raw = be.AppendUint64(raw, want.id)
	raw = append(raw, 0, 0, 0, 0, 0, 0, designated, 1, 0x80, 1)
	raw = append(raw, initialFrame[:]...)
	actual, tx, err := parseTimed(input, raw)
	if err != nil || !reflect.DeepEqual(actual, want) || !slices.Equal(tx, []action{{0x8001, initialFrame}}) {
		t.Fatalf("parsed %+v, tx %v, error %v", actual, tx, err)
	}
	for cut := range len(raw) {
		if _, _, err := parseTimed(input, raw[:cut]); err == nil {
			t.Fatalf("accepted %d-byte prefix", cut)
		}
	}
	for _, offset := range []int{49, 88} {
		bad := bytes.Clone(raw)
		bad[offset] = 2
		if _, _, err := parseTimed(input, bad); err == nil {
			t.Fatalf("accepted malformed flag at %d", offset)
		}
	}
	be.PutUint64(raw[89:], 9)
	if _, _, err := parseTimed(input, raw); err == nil {
		t.Fatal("accepted stale deadline")
	}
}

func TestTimedDriver(t *testing.T) {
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
	pair := newTimed(examples()[0].g.initial[1])
	two := newTimed(examples()[2].g.initial[1])
	const p, q = 0x8001, 0x8002

	apply := func(t *testing.T, b timedBridge, e event) (timedBridge, []action) {
		t.Helper()
		next, tx, err := d.timed(b, e)
		if err != nil {
			t.Fatalf("event %+v at tick %d, due %d: %v", e, b.now, b.due, err)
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

	t.Run("hello", func(t *testing.T) {
		b, tx := apply(t, pair, event{kind: start, now: 20})
		if len(tx) != 1 || b.helloAt != 532 || b.due != 276 || b.timers[0].hold != 276 {
			t.Fatalf("start %+v tx %v", b, tx)
		}
		b, out := apply(t, b, event{kind: advance, now: 276})
		if len(out) != 0 || b.due != 532 {
			t.Fatalf("hold %+v tx %v", b, out)
		}
		b, out = apply(t, b, event{kind: advance, now: 532})
		if !slices.Equal(tx, out) || b.helloAt != 1044 || b.due != 788 {
			t.Fatalf("hello %+v tx %v", b, out)
		}
	})
	t.Run("clock", func(t *testing.T) {
		reject(t, pair, event{kind: advance}, invalid)
		reject(t, pair, event{receive, 0, p, initialFrame[:]}, invalid)
		b, _ := apply(t, pair, event{kind: start, now: 20})
		for _, e := range []event{
			{kind: start, now: 20}, {kind: advance, now: 19}, {kind: advance, now: 277},
			{kind: advance, now: 20, ingress: p}, {receive, 276, p, initialFrame[:]},
			{receive, 20, q, initialFrame[:]}, {receive, 19, p, initialFrame[:]},
		} {
			reject(t, b, e, invalid)
		}
		for _, offset := range []int{49, 88} {
			buf := b.appendTimedState(make([]byte, 4))
			buf[4+offset] = 2
			if _, err := d.exchange(buf, event{kind: advance, now: 20}, timedFrame); !errors.Is(err, invalid) {
				t.Fatalf("invalid request flag at %d got %v", offset, err)
			}
		}
		// Static and timed requests may share the same process in either order.
		if _, _, err := d.step(pair.bridge, event{kind: start}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("max_age", func(t *testing.T) {
		b, _ := apply(t, pair, event{kind: start})
		f := initialFrame
		for _, age := range []uint16{5120, 5121} {
			be.PutUint16(f[27:], age)
			reject(t, b, event{receive, 10, p, f[:]}, invalid)
		}
		be.PutUint16(f[27:], 5119)
		b, _ = apply(t, b, event{receive, 10, p, f[:]})
		if b.parent != p || b.due != 11 || b.helloAt != 0 {
			t.Fatalf("one tick left %+v", b)
		}
		reject(t, b, event{receive, 11, p, initialFrame[:]}, invalid)
		b, _ = apply(t, b, event{kind: advance, now: 11})
		if b.parent != 0 || b.root != b.id || b.ports[0].present || b.helloAt != 523 {
			t.Fatalf("expired %+v", b)
		}
		b, _ = apply(t, b, event{receive, 11, p, initialFrame[:]})
		if b.parent != p || b.timers[0].expires != 5131 {
			t.Fatalf("same-tick refresh %+v", b)
		}
	})
	t.Run("refresh", func(t *testing.T) {
		b, _ := apply(t, pair, event{kind: start})
		b, _ = apply(t, b, event{receive, 1, p, initialFrame[:]})
		b, _ = apply(t, b, event{receive, 200, p, initialFrame[:]})
		worse := initialFrame
		be.PutUint32(worse[13:], 1)
		b, _ = apply(t, b, event{receive, 240, p, worse[:]})
		b, _ = apply(t, b, event{kind: advance, now: 256})
		if b.due != 5320 || b.helloAt != 0 || b.ports[0].best != initialFrame {
			t.Fatalf("refresh %+v", b)
		}
		b, _ = apply(t, b, event{kind: advance, now: 5121})
		if b.parent != p {
			t.Fatalf("expired before refreshed deadline %+v", b)
		}
		b, tx := apply(t, b, event{kind: advance, now: 5320})
		if b.parent != 0 || b.helloAt != 5832 || len(tx) != 1 {
			t.Fatalf("root timeout %+v tx %v", b, tx)
		}
	})
	t.Run("simultaneous_expiry", func(t *testing.T) {
		b, _ := apply(t, two, event{kind: start})
		b, _ = apply(t, b, event{receive, 1, p, initialFrame[:]})
		b, _ = apply(t, b, event{receive, 1, q, initialFrame[:]})
		b, tx := apply(t, b, event{kind: advance, now: 256})
		if !slices.Equal(b.roles, []byte{rootPort, blocked}) || len(tx) != 0 ||
			b.timers[0].expires != 5121 || b.timers[1].expires != 5121 {
			t.Fatalf("unexpected blocked port or hold release %+v tx %v", b, tx)
		}
		b, tx = apply(t, b, event{kind: advance, now: 5121})
		if b.root != b.id || b.ports[0].present || b.ports[1].present ||
			len(tx) != 2 || tx[0].port != p || tx[1].port != q {
			t.Fatalf("simultaneous expiration %+v tx %v", b, tx)
		}
	})
	t.Run("mixed_profiles", func(t *testing.T) {
		// q initially learns the root through bridge 2. The direct path on
		// p advertises a shorter Max Age, which must also govern q's record.
		receiver := newTimed(bridge{id: 3, ports: []port{{id: p, cost: 1}, {id: q, cost: 1}}})
		b, _ := apply(t, receiver, event{kind: start})
		via := initialFrame
		be.PutUint64(via[5:], 1)
		be.PutUint32(via[13:], 1)
		be.PutUint64(via[17:], 2)
		b, _ = apply(t, b, event{receive, 1, q, via[:]})
		if b.parent != q || b.timers[1].expires != 5121 {
			t.Fatalf("unexpected first path %+v", b)
		}
		direct := initialFrame
		be.PutUint64(direct[5:], 1)
		be.PutUint64(direct[17:], 1)
		be.PutUint16(direct[29:], 1536)
		be.PutUint16(direct[31:], 256)
		be.PutUint16(direct[33:], 1024)
		b, _ = apply(t, b, event{receive, 2, p, direct[:]})
		if b.parent != p || b.maxAge != 1536 || b.hello != 256 || b.delay != 1024 ||
			b.timers[1].expires != 1537 || b.timers[0].expires != 1538 {
			t.Fatalf("bridge timer profile not applied to both ports %+v", b)
		}
		b, _ = apply(t, b, event{kind: advance, now: 256})
		if b.due != 1537 {
			t.Fatalf("wrong first expiration %+v", b)
		}
		b, _ = apply(t, b, event{kind: advance, now: 1537})
		if b.due != 1538 || b.parent != p || b.ports[1].present || !b.ports[0].present {
			t.Fatalf("expected only q to expire %+v", b)
		}
		b, _ = apply(t, b, event{kind: advance, now: 1538})
		if b.root != b.id || b.parent != 0 || b.maxAge != 5120 || b.hello != 512 ||
			b.delay != 3840 || b.helloAt != 1538+512 {
			t.Fatalf("failed to restore local timers %+v", b)
		}
	})
	t.Run("profile_changes", func(t *testing.T) {
		// Exercise both directions of a change, including immediate expiry.
		// Compute the backup deadline directly from the original arrival.
		limits := []uint16{1536, 5120, 6144, 10240}
		for _, old := range limits {
			primary := initialFrame
			be.PutUint64(primary[5:], 1)
			be.PutUint64(primary[17:], 1)
			be.PutUint16(primary[29:], old)
			be.PutUint16(primary[31:], 256)
			be.PutUint16(primary[33:], 7680)
			receiver := newTimed(bridge{id: 3, ports: []port{{id: p, cost: 1}, {id: q, cost: 1}}})
			b, _ := apply(t, receiver, event{kind: start})
			b, _ = apply(t, b, event{receive, 1, p, primary[:]})
			for _, age := range []uint16{0, old - 20} {
				backup := primary
				be.PutUint32(backup[13:], 1)
				be.PutUint64(backup[17:], 2)
				be.PutUint16(backup[27:], age)
				withBackup, _ := apply(t, b, event{receive, 2, q, backup[:]})
				for _, limit := range limits {
					refresh := primary
					be.PutUint16(refresh[29:], limit)
					next, _ := apply(t, withBackup, event{receive, 10, p, refresh[:]})
					var want uint64
					if int(age)+8 < int(limit) {
						want = 2 + uint64(limit) - uint64(age)
					}
					if next.timers[1].expires != want || next.ports[1].present != (want != 0) ||
						next.maxAge != limit || next.timers[0].expires != 10+uint64(limit) ||
						(next.roles[1] == blocked) != (want != 0) {
						t.Fatalf("Max Age %d to %d, age %d, want backup deadline %d, got %+v", old, limit, age, want, next)
					}
					// A returned state must itself be a valid input at this tick.
					same, tx := apply(t, next, event{kind: advance, now: 10})
					if !reflect.DeepEqual(next, same) || len(tx) != 0 {
						t.Fatalf("zero-duration advance changed state %+v to %+v", next, same)
					}
				}
			}
		}
	})
	t.Run("backup", func(t *testing.T) {
		b, _ := apply(t, two, event{kind: start})
		b, _ = apply(t, b, event{receive, 1, p, initialFrame[:]})
		b, _ = apply(t, b, event{receive, 100, q, initialFrame[:]})
		b, _ = apply(t, b, event{kind: advance, now: 256})
		if b.parent != p || b.due != 5121 || b.timers[1].expires != 5220 {
			t.Fatalf("unexpected backup before expiration %+v", b)
		}
		// No fresh BPDU arrives at expiration. The live backup must win now.
		b, _ = apply(t, b, event{kind: advance, now: 5121})
		if b.parent != q || b.root != be.Uint64(initialFrame[5:]) || b.helloAt != 0 ||
			b.ports[0].present || !slices.Equal(b.roles, []byte{designated, rootPort}) {
			t.Fatalf("failed to promote backup at expiration %+v", b)
		}
	})
	t.Run("sender_port_change", func(t *testing.T) {
		b, _ := apply(t, pair, event{kind: start})
		b, _ = apply(t, b, event{receive, 1, p, initialFrame[:]})
		f := initialFrame
		be.PutUint16(f[25:], q)
		b, _ = apply(t, b, event{receive, 2, p, f[:]})
		if b.ports[0].best != f || b.timers[0].expires != 5122 {
			t.Fatalf("remote sender port change did not refresh %+v", b)
		}
	})
	t.Run("hold", func(t *testing.T) {
		b, _ := apply(t, two, event{kind: start})
		b, tx := apply(t, b, event{receive, 30, p, initialFrame[:]})
		if len(tx) != 0 || !b.timers[1].pending {
			t.Fatalf("expected hold %+v tx %v", b, tx)
		}
		// A refresh during hold changes both the age and the root timer profile.
		f := initialFrame
		be.PutUint16(f[27:], 127)
		be.PutUint16(f[29:], 18*256)
		be.PutUint16(f[31:], 3*256)
		be.PutUint16(f[33:], 13*256)
		b, tx = apply(t, b, event{receive, 120, p, f[:]})
		if len(tx) != 0 || b.timers[0].expires != 120+18*256-127 {
			t.Fatalf("unexpected refresh %+v tx %v", b, tx)
		}
		b, tx = apply(t, b, event{kind: advance, now: 256})
		be.PutUint32(f[13:], uint32(two.ports[0].cost))
		be.PutUint64(f[17:], two.id)
		be.PutUint16(f[25:], q)
		be.PutUint16(f[27:], 127+256-120+1)
		if !slices.Equal(tx, []action{{q, f}}) || b.timers[1].pending || b.timers[1].hold != 512 {
			t.Fatalf("hold sent stale configuration %+v tx %v want %v", b, tx, f)
		}
		b, _ = apply(t, b, event{kind: advance, now: 512})
		b, tx = apply(t, b, event{kind: advance, now: b.due})
		if b.root != b.id || b.helloAt != b.now+512 || len(tx) != 2 || !bytes.Equal(tx[0].data[27:], initialFrame[27:]) {
			t.Fatalf("did not restore local timer values %+v tx %v", b, tx)
		}
	})
	t.Run("no_expired_relay", func(t *testing.T) {
		b, _ := apply(t, two, event{kind: start})
		b, _ = apply(t, b, event{kind: advance, now: 256})
		f := initialFrame
		be.PutUint16(f[27:], 5119)
		b, tx := apply(t, b, event{receive, 300, p, f[:]})
		if b.parent != p || len(tx) != 0 || b.due != 301 {
			t.Fatalf("expired relay %+v tx %v", b, tx)
		}
	})
	t.Run("invalid_profile", func(t *testing.T) {
		b, _ := apply(t, pair, event{kind: start})
		for _, edit := range []struct {
			offset int
			value  uint16
		}{
			{31, 0}, {31, 10*256 + 1}, {29, 5 * 256}, {29, 41 * 256}, {33, 3 * 256}, {33, 31 * 256},
			{31, 10 * 256}, {33, 10 * 256},
		} {
			f := initialFrame
			be.PutUint16(f[edit.offset:], edit.value)
			reject(t, b, event{receive, 1, p, f[:]}, invalid)
		}
	})
	t.Run("returned_bpdu", func(t *testing.T) {
		receiver := newTimed(bridge{id: 3, ports: []port{{id: p, cost: 1}}})
		b, _ := apply(t, receiver, event{kind: start})
		remote := initialFrame
		be.PutUint64(remote[5:], 1)
		be.PutUint32(remote[13:], 2)
		be.PutUint64(remote[17:], 4)
		be.PutUint16(remote[29:], 6144)
		b, _ = apply(t, b, event{receive, 1, p, remote[:]})
		if b.root != 1 || b.parent != p || b.maxAge != 6144 {
			t.Fatalf("unexpected remote root %+v", b)
		}
		// Our own advertisement supersedes 4's but cannot be a root path.
		// Returning to local defaults changes the lifetime in both cases.
		for _, limit := range []uint16{5120, 6144} {
			self := remote
			be.PutUint64(self[17:], 3)
			be.PutUint16(self[27:], 1)
			be.PutUint16(self[29:], limit)
			root, _ := apply(t, b, event{receive, 2, p, self[:]})
			if root.root != 3 || root.parent != 0 || root.maxAge != 5120 ||
				root.timers[0].expires != 5121 || root.roles[0] != blocked {
				t.Fatalf("returned BPDU with Max Age %d left inconsistent timers %+v", limit, root)
			}
			next, _ := apply(t, root, event{kind: advance, now: 256})
			if next.due != 514 || next.timers[0].expires != 5121 {
				t.Fatalf("lost root timers after advance %+v", next)
			}
		}
	})
	t.Run("backup_near_clock_limit", func(t *testing.T) {
		const end = uint64(math.MaxUint64)
		receiver := newTimed(bridge{id: 3, ports: []port{{id: p, cost: 1}, {id: q, cost: 1}}})
		b, _ := apply(t, receiver, event{kind: start, now: end - 2500})
		primary := initialFrame
		be.PutUint64(primary[5:], 1)
		be.PutUint64(primary[17:], 1)
		be.PutUint16(primary[29:], 1536)
		be.PutUint16(primary[31:], 256)
		be.PutUint16(primary[33:], 1024)
		b, _ = apply(t, b, event{receive, end - 2499, p, primary[:]})
		backup := initialFrame
		be.PutUint64(backup[5:], 1)
		be.PutUint32(backup[13:], 1)
		be.PutUint64(backup[17:], 2)
		be.PutUint16(backup[27:], 1)
		// The backup's advertised limit would overflow. Only the current
		// bridge limit applies until this port is elected and refreshed.
		b, _ = apply(t, b, event{receive, end - 2300, q, backup[:]})
		if b.parent != p || b.timers[0].expires != end-963 || b.timers[1].expires != end-765 {
			t.Fatalf("incorrect active deadlines %+v", b)
		}
		b, _ = apply(t, b, event{kind: advance, now: end - 2244})
		// Fork here. A better root discards the record on q. Extending that
		// discarded record to the new Max Age would spuriously overflow.
		better := initialFrame
		be.PutUint64(better[5:], 0)
		be.PutUint32(better[13:], 1)
		be.PutUint64(better[17:], 1)
		be.PutUint16(better[27:], 4000)
		switched, tx := apply(t, b, event{receive, end - 2200, p, better[:]})
		if switched.root != 0 || switched.parent != p || switched.maxAge != 5120 ||
			switched.timers[0].expires != end-1080 || switched.timers[1].expires != 0 ||
			switched.ports[1].present || switched.roles[1] != designated ||
			len(tx) != 1 || tx[0].port != q || be.Uint16(tx[0].data[27:]) != 4001 {
			t.Fatalf("bad profile switch %+v tx %v", switched, tx)
		}
		// Keeping q blocked instead requires a real, representable deadline.
		be.PutUint64(better[5:], 1)
		be.PutUint32(better[13:], 0)
		reject(t, b, event{receive, end - 2200, p, better[:]}, overflow)
		b, _ = apply(t, b, event{kind: advance, now: end - 963})
		if b.parent != q || b.root != 1 || b.cost != 2 || b.due != end-765 || b.maxAge != 1536 {
			t.Fatalf("failed backup promotion near clock limit %+v", b)
		}
		// After promotion the advertised limit applies on refresh.
		reject(t, b, event{receive, b.now, q, backup[:]}, overflow)
	})
	t.Run("overflow", func(t *testing.T) {
		reject(t, pair, event{kind: start, now: math.MaxUint64 - 511}, overflow)
		b, _ := apply(t, pair, event{kind: start, now: math.MaxUint64 - 512})
		if b.helloAt != math.MaxUint64 {
			t.Fatalf("lost maximum deadline %+v", b)
		}
		reject(t, b, event{receive, b.now, p, initialFrame[:]}, overflow)
		b, _ = apply(t, b, event{kind: advance, now: b.due})
		reject(t, b, event{kind: advance, now: math.MaxUint64}, overflow)
		b, _ = apply(t, pair, event{kind: start})
		f := initialFrame
		be.PutUint32(f[13:], math.MaxUint32)
		reject(t, b, event{receive, 1, p, f[:]}, overflow)
	})
}
