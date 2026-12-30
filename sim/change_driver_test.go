// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"math"
	"reflect"
	"slices"
	"testing"
)

func TestChangeDriver(t *testing.T) {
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

	const p, q, mac = 0x8001, 0x8002, 0x020000000010
	tcn := []byte{0, 0, 0, 128}
	upstream := action{p, bpdu{0, 0, 0, 128}}
	two := newChange(examples()[2].g.initial[1])
	learn := func(now uint64, id uint16, addr uint64) event {
		return event{source, now, id, be.AppendUint64(nil, addr)}
	}
	apply := func(t *testing.T, b timedBridge, e event) (timedBridge, []action) {
		t.Helper()
		next, tx, err := d.timed(b, e)
		if err != nil {
			t.Fatalf("event %+v at tick %d due %d: %v", e, b.now, b.due, err)
		}
		return next, tx
	}
	reject := func(t *testing.T, b timedBridge, e event, want error) {
		t.Helper()
		next, tx, err := d.timed(b, e)
		if !errors.Is(err, want) || len(tx) != 0 || !reflect.DeepEqual(next, b) {
			t.Fatalf("event %+v expected %v without transition, got %+v, tx %v, error %v", e, want, next, tx, err)
		}
	}
	through := func(t *testing.T, b timedBridge, tick uint64) timedBridge {
		t.Helper()
		for b.due != 0 && b.due <= tick {
			b, _ = apply(t, b, event{kind: advance, now: b.due})
		}
		return b
	}

	t.Run("hold", func(t *testing.T) {
		b, tx := apply(t, two, event{kind: start})
		if b.change.tc || b.change.ageing != 76800 || len(tx) != 2 || tx[0].data[4] != 0 || tx[1].data[4] != 0 {
			t.Fatalf("initial state %+v tx %v", b.change, tx)
		}
		b, tx = apply(t, b, event{receive, 1, p, []byte{0, 0, 7, 128, 0xaa}})
		if len(tx) != 0 || !b.change.tc || b.change.until != 8961 || b.change.ageing != 3840 ||
			!slices.Equal(b.change.ack, []bool{true, false}) || !b.timers[0].pending {
			t.Fatalf("expected TCA held on p %+v tx %v", b.change, tx)
		}
		b, tx = apply(t, b, event{receive, 2, p, tcn})
		if b.change.until != 8962 || len(tx) != 0 {
			t.Fatalf("duplicate did not extend TC under Hold %+v tx %v", b.change, tx)
		}
		b, tx = apply(t, b, event{kind: advance, now: 256})
		if len(tx) != 1 || tx[0].port != p || tx[0].data[4] != 0x81 || b.change.ack[0] {
			t.Fatalf("expected a single TC+TCA on p %+v tx %v", b.change, tx)
		}
		b, tx = apply(t, b, event{kind: advance, now: 512})
		if len(tx) != 2 || tx[0].data[4] != 1 || tx[1].data[4] != 1 {
			t.Fatalf("TCA leaked into periodic BPDUs %v", tx)
		}
		// Both ports enter Forwarding at tick 7680, restarting the root TC timer.
		b = through(t, b, 16639)
		if b.change.until != 16640 || !b.change.tc || b.due != 16640 {
			t.Fatalf("TC ended early %+v due %d", b.change, b.due)
		}
		reject(t, b, event{receive, 16640, p, tcn}, invalid)
		b, _ = apply(t, b, event{kind: advance, now: 16640})
		if b.change.tc || b.change.until != 0 || b.change.ageing != 76800 {
			t.Fatalf("TC survived expiry %+v", b.change)
		}
	})

	t.Run("suppressed", func(t *testing.T) {
		// Hold ends with only one tick of lifetime left for the root
		// information. The relay would reach Max Age, so keep TCA pending
		// until an actual transmission after the root expires.
		b, _ := apply(t, two, event{kind: start})
		old := initialFrame
		be.PutUint16(old[27:], 4864)
		b, _ = apply(t, b, event{receive, 1, p, old[:]})
		b, _ = apply(t, b, event{receive, 2, q, tcn})
		b, tx := apply(t, b, event{kind: advance, now: 256})
		if len(tx) != 0 || !b.change.ack[1] || b.due != 257 {
			t.Fatalf("suppressed BPDU consumed TCA at Hold expiry %+v, tx %v", b.change, tx)
		}
		b, tx = apply(t, b, event{kind: advance, now: 257})
		if len(tx) != 2 || tx[1].port != q || tx[1].data[4] != 129 || b.change.ack[1] || b.change.retry != 0 {
			t.Fatalf("pending TCA lost on root promotion %+v, tx %v", b.change, tx)
		}
	})

	t.Run("retry", func(t *testing.T) {
		b, _ := apply(t, two, event{kind: start})
		remote := initialFrame
		be.PutUint16(remote[31:], 768) // TCN retries use the bridge's own Hello Time.
		b, _ = apply(t, b, event{receive, 1, p, remote[:]})
		b, tx := apply(t, b, event{receive, 2, p, tcn})
		if len(tx) != 0 || b.change.retry != 0 || b.change.ack[0] {
			t.Fatalf("accepted TCN on root port %+v tx %v", b.change, tx)
		}
		b = through(t, b, 256)
		b, tx = apply(t, b, event{receive, 257, q, tcn})
		if !slices.Equal(tx, []action{upstream}) || b.change.retry != 769 || !b.change.ack[1] {
			t.Fatalf("expected upstream TCN and held acknowledgement %+v tx %v", b.change, tx)
		}
		b, tx = apply(t, b, event{receive, 258, q, tcn})
		if len(tx) != 0 || b.change.retry != 769 {
			t.Fatalf("duplicate notification changed retry %+v tx %v", b.change, tx)
		}
		b, tx = apply(t, b, event{kind: advance, now: 512})
		if len(tx) != 1 || tx[0].port != q || tx[0].data[4] != 128 || b.change.ack[1] {
			t.Fatalf("expected TCA without TC %+v tx %v", b.change, tx)
		}
		bad := remote
		bad[4] = 0x81
		be.PutUint32(bad[13:], 10)
		b, _ = apply(t, b, event{receive, 513, p, bad[:]})
		b = through(t, b, 768)
		if b.due != 769 || b.change.tc || b.change.retry != 769 {
			t.Fatalf("inferior TCA changed notification state %+v due %d", b.change, b.due)
		}
		remote[4] = 0x81
		reject(t, b, event{receive, 769, p, remote[:]}, invalid)
		reject(t, b, event{kind: advance, now: 770}, invalid)
		b, tx = apply(t, b, event{kind: advance, now: 769})
		if !slices.Equal(tx, []action{upstream}) || b.change.retry != 1281 {
			t.Fatalf("expected retransmission %+v tx %v", b.change, tx)
		}
		b, tx = apply(t, b, event{receive, 770, p, remote[:]})
		if b.change.retry != 0 || !b.change.tc || b.change.until != 0 ||
			len(tx) != 1 || tx[0].port != q || tx[0].data[4] != 1 {
			t.Fatalf("relay should copy TC only %+v tx %v", b.change, tx)
		}
		b, _ = apply(t, b, event{receive, 771, p, initialFrame[:]})
		b, tx = apply(t, b, event{kind: advance, now: 1026})
		if b.change.tc || b.change.ageing != 76800 || len(tx) != 1 || tx[0].data[4] != 0 {
			t.Fatalf("held relay kept stale TC %+v tx %v", b.change, tx)
		}
	})

	t.Run("reclassify", func(t *testing.T) {
		b, _ := apply(t, two, event{kind: start})
		b, _ = apply(t, b, event{receive, 1, p, initialFrame[:]})
		b, _ = apply(t, b, event{receive, 2, q, tcn})
		if !b.change.ack[1] || b.change.retry != 514 {
			t.Fatalf("missing initial held acknowledgement %+v", b.change)
		}
		// A different segment cannot acknowledge our TCN. Losing the
		// Designated role there also cancels the outstanding TCA.
		backup := initialFrame
		backup[4] = 0x81
		b, _ = apply(t, b, event{receive, 3, q, backup[:]})
		b, tx := apply(t, b, event{receive, 4, q, tcn})
		if b.roles[1] != blocked || b.change.tc || b.change.ack[1] || b.change.retry != 514 || len(tx) != 0 {
			t.Fatalf("blocked port affected signalling %+v tx %v", b.change, tx)
		}
		b, tx = apply(t, b, event{kind: advance, now: 256})
		if len(tx) != 0 {
			t.Fatalf("stale configuration %v", tx)
		}
	})

	t.Run("late_ack", func(t *testing.T) {
		// A TCA in flight through q belongs to the notification at tick 2.
		// The current notification left through p at tick 5.
		near, far := initialFrame, initialFrame
		be.PutUint64(near[5:], 10)
		be.PutUint64(near[17:], 10)
		be.PutUint64(far[5:], 20)
		be.PutUint64(far[17:], 20)
		b, _ := apply(t, two, event{kind: start})
		b, _ = apply(t, b, event{receive, 1, q, near[:]})
		b, tx := apply(t, b, event{receive, 2, p, tcn})
		if !slices.Equal(tx, []action{{q, tcnFrame}}) {
			t.Fatalf("missing original TCN %+v", tx)
		}
		b, _ = apply(t, b, event{disable, 4, q, nil})
		b, tx = apply(t, b, event{receive, 5, p, far[:]})
		if b.change.retry != 517 || !slices.Equal(tx, []action{upstream}) {
			t.Fatalf("missing TCN through p %+v", tx)
		}
		b, _ = apply(t, b, event{enable, 6, q, nil})
		b = through(t, b, 256)
		near[4] = 128
		b, tx = apply(t, b, event{receive, 257, q, near[:]})
		if b.parent != q || b.change.retry != 769 || len(tx) == 0 || tx[len(tx)-1] != (action{q, tcnFrame}) {
			t.Fatalf("late TCA on q cancelled another path's TCN: retry=%d tx=%v", b.change.retry, tx)
		}
		b = through(t, b, 769)
		if b.change.retry != 1281 {
			t.Fatalf("no subsequent retry on q %+v", b.change)
		}
		b, _ = apply(t, b, event{receive, 770, q, near[:]})
		if b.change.retry != 0 {
			t.Fatal("matching acknowledgement did not stop retry")
		}
	})

	t.Run("new_sender", func(t *testing.T) {
		// Same local port, different designated sender or sender port.
		for _, field := range []int{5, 17, 25} {
			first := initialFrame
			be.PutUint64(first[5:], 10)
			be.PutUint64(first[17:], 40)
			b, _ := apply(t, two, event{kind: start})
			b, _ = apply(t, b, event{receive, 1, p, first[:]})
			b, _ = apply(t, b, event{receive, 2, q, tcn})
			first[4] = 128
			if field == 5 {
				be.PutUint64(first[5:], 8)
			} else if field == 17 {
				be.PutUint64(first[17:], 30)
			} else {
				be.PutUint16(first[25:], 0x8003)
			}
			b, tx := apply(t, b, event{receive, 3, p, first[:]})
			if b.change.retry != 515 || !slices.Equal(tx, []action{upstream}) {
				t.Fatalf("changed sender at offset %d cancelled TCN: retry=%d tx=%v", field, b.change.retry, tx)
			}
		}
	})

	t.Run("root_change", func(t *testing.T) {
		b, _ := apply(t, two, event{kind: start})
		b, _ = apply(t, b, event{receive, 1, p, initialFrame[:]})
		b = through(t, b, 5000)
		b, _ = apply(t, b, event{receive, 5000, q, tcn})
		if b.change.retry != 5512 {
			t.Fatalf("missing TCN timer %+v", b.change)
		}
		b, tx := apply(t, b, event{kind: advance, now: 5121})
		if b.root != b.id || !b.change.tc || b.change.until != 5121+8960 || b.change.retry != 0 ||
			len(tx) == 0 || tx[0].port != p || tx[0].data[4] != 1 {
			t.Fatalf("root promotion did not replace TCN with TC %+v tx %v", b.change, tx)
		}
		b, tx = apply(t, b, event{receive, 5122, p, initialFrame[:]})
		if b.parent != p || b.change.tc || b.change.until != 0 || b.change.retry != 5634 ||
			!slices.Equal(tx, []action{upstream}) {
			t.Fatalf("former root did not notify its parent %+v tx %v", b.change, tx)
		}
	})

	t.Run("fdb", func(t *testing.T) {
		b, _ := apply(t, two, event{kind: start})
		b, _ = apply(t, b, learn(1, p, mac))
		if len(b.change.entries) != 0 {
			t.Fatal("learned while Listening")
		}
		b = through(t, b, 3840)
		b, _ = apply(t, b, learn(3840, p, mac))
		b, _ = apply(t, b, learn(3841, q, mac+1))
		b = through(t, b, 7679)
		if len(b.change.entries) != 2 || b.change.ageing != 76800 {
			t.Fatalf("missing Learning entries %+v", b.change)
		}
		// Entering TC shortens the lifetime. One entry reaches it exactly.
		b, _ = apply(t, b, event{kind: advance, now: 7680})
		if b.change.ageing != 3840 || b.due != 7681 || !slices.Equal(b.change.entries, []macEntry{{mac + 1, q, 3841}}) {
			t.Fatalf("wrong TC ageing %+v due %d", b.change, b.due)
		}
		reject(t, b, learn(7681, p, mac+1), invalid)
		reject(t, b, event{kind: advance, now: 7682}, invalid)
		b = through(t, b, 7681)
		if len(b.change.entries) != 0 {
			t.Fatalf("stale entry at exact deadline %+v", b.change)
		}
		// On a separate branch the TC window and an entry expire together.
		// The longer ordinary lifetime cannot revive the expired binding.
		edge := through(t, b, 12800)
		edge, _ = apply(t, edge, learn(12800, p, mac))
		edge, _ = apply(t, edge, learn(12801, p, mac+1))
		edge = through(t, edge, 16641)
		if edge.change.tc || !slices.Equal(edge.change.entries, []macEntry{{mac + 1, p, 12801}}) {
			t.Fatalf("wrong MACs across TC expiry %+v", edge.change)
		}
		b, _ = apply(t, b, learn(7682, p, mac))
		b, _ = apply(t, b, learn(7683, q, mac))
		b, _ = apply(t, b, learn(7684, q, mac))
		if !slices.Equal(b.change.entries, []macEntry{{mac, q, 7684}}) {
			t.Fatalf("move or refresh failed %+v", b.change)
		}
		b, _ = apply(t, b, event{disable, 7685, q, nil})
		if len(b.change.entries) != 0 {
			t.Fatalf("disabled port retained learned entries %+v", b.change)
		}
		b = through(t, b, 17000)
		b, _ = apply(t, b, learn(17000, p, mac))
		b = through(t, b, 17000+76800-1)
		if b.change.tc || b.due != 17000+76800 || !slices.Equal(b.change.entries, []macEntry{{mac, p, 17000}}) {
			t.Fatalf("ordinary ageing deadline %+v due %d", b.change, b.due)
		}
		b = through(t, b, 17000+76800)
		if len(b.change.entries) != 0 {
			t.Fatal("ordinary ageing did not expire entry")
		}
	})

	t.Run("capacity", func(t *testing.T) {
		b, _ := apply(t, two, event{kind: start})
		b = through(t, b, 3840)
		for n := uint64(255); n > 0; n-- {
			b, _ = apply(t, b, learn(3840, p, mac+n))
		}
		b, _ = apply(t, b, learn(3841, p, mac))
		b, _ = apply(t, b, learn(3842, q, mac+120))
		if len(b.change.entries) != 255 {
			t.Fatalf("capacity %d", len(b.change.entries))
		}
		for i, item := range b.change.entries {
			want := macEntry{mac + uint64(i) + 1, p, 3840}
			if i == 119 {
				want.port, want.seen = q, 3842
			}
			if item != want {
				t.Fatalf("full FDB entry %d = %+v want %+v", i, item, want)
			}
		}
	})

	t.Run("invalid", func(t *testing.T) {
		b, _ := apply(t, two, event{kind: start})
		for _, e := range []event{
			{receive, 1, p, tcn[:3]}, {receive, 1, p, []byte{0, 1, 0, 128}},
			{receive, 1, p, []byte{0, 0, 0, 129}}, {receive, 1, 0, tcn}, {receive, 1, 0x8003, tcn},
			{source, 1, p, make([]byte, 7)}, {source, 1, p, make([]byte, 9)},
			learn(1, 0, mac), learn(1, 0x8003, mac), learn(1, p, 0),
			learn(1, p, 0x010000000001), learn(1, p, 1<<48),
		} {
			reject(t, b, e, invalid)
		}
		b, _ = apply(t, b, event{disable, 1, p, nil})
		reject(t, b, event{receive, 2, p, tcn}, invalid)
		reject(t, b, learn(2, p, mac), invalid)
		// Reject snapshots with an impossible timer, an acknowledgement on
		// a disabled port, or an entry on a port that cannot learn.
		for _, c := range []changeState{
			{retry: 2, ack: []bool{false, false}},
			{until: 2, ack: []bool{false, false}},
			{tc: true, until: 1, ack: []bool{false, false}},
			{ack: []bool{true, false}},
			{ack: []bool{false, false}, entries: []macEntry{{mac, q, 1}}},
		} {
			b.change = &c
			reject(t, b, event{kind: advance, now: 2}, invalid)
		}
	})

	t.Run("overflow", func(t *testing.T) {
		const end = uint64(math.MaxUint64)
		b, _ := apply(t, two, event{kind: start, now: end - 8961})
		b, _ = apply(t, b, event{receive, end - 8960, p, tcn})
		if !b.change.tc || b.change.until != end {
			t.Fatalf("lost last representable root TC deadline %+v", b.change)
		}
		reject(t, b, event{receive, end - 8959, p, tcn}, overflow)

		// Choose Max Age information that stays live past the notification
		// but expires before the end of the clock. Hold still fits either way.
		const base = end - 10000
		b, _ = apply(t, two, event{kind: start, now: base})
		b, _ = apply(t, b, event{receive, base + 1, p, initialFrame[:]})
		b = through(t, b, base+4801)
		b, _ = apply(t, b, event{receive, base + 4801, p, initialFrame[:]})
		b = through(t, b, base+7680)
		ack := initialFrame
		ack[4] = 128
		be.PutUint16(ack[27:], 3000)
		b, _ = apply(t, b, event{receive, base + 7681, p, ack[:]})
		b = through(t, b, end-512)
		b, _ = apply(t, b, learn(end-512, q, mac))
		if len(b.change.entries) != 1 || b.change.retry != 0 || b.due != base+9801 {
			t.Fatalf("unrepresentable ageing timer corrupted schedule %+v due %d", b.change, b.due)
		}
		last, _ := apply(t, b, event{receive, end - 512, q, tcn})
		if last.change.retry != end {
			t.Fatalf("lost last representable TCN deadline %+v", last.change)
		}
		reject(t, b, event{receive, end - 511, q, tcn}, overflow)
	})
}
