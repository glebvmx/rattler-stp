// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

// A legacy branch notifies the classic root on p. The root acknowledges
// only p, advertises TC to the mixed bridge on q, then that bridge
// re-probes its upstream. No invented TCA is injected into migration.
func TestMixedNotification(t *testing.T) {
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
	newNode := func(id uint64) bridge {
		return bridge{id: id, ports: []port{{id: p, cost: 4}, {id: q, cost: 4}}}
	}
	step := func(b *timedBridge, e event) []action {
		next, tx, err := d.timed(*b, e)
		if err != nil {
			t.Fatalf("classic bridge %d at %d: %v", b.id, e.now, err)
		}
		*b = next
		return tx
	}
	root, branch := newChange(newNode(1)), newChange(newNode(2))
	var mixed mixedBridge
	mixed.bridge = newNode(3)
	move := func(e event, epoch uint64) []mixedAction {
		next, tx, err := differentialMixed(d, mixed, e, epoch)
		if err != nil {
			t.Fatalf("migration at %d: %v", e.now, err)
		}
		mixed = next
		return tx
	}
	initial := step(&root, event{})
	step(&branch, event{})
	move(event{}, 0)
	if len(initial) != 2 || initial[0].port != p || initial[1].port != q {
		t.Fatal(initial)
	}
	step(&branch, event{receive, 1, p, initial[0].data[:]})
	move(event{receive, 1, p, initial[1].data[:]}, 0)
	notify := step(&branch, event{receive, 2, q, tcnFrame[:4]})
	if len(notify) != 1 || notify[0].port != p || notify[0].data != tcnFrame || branch.change.retry != 514 {
		t.Fatalf("notification %v retry %d", notify, branch.change.retry)
	}
	step(&root, event{receive, 3, p, notify[0].data[:4]})
	ack := step(&root, event{kind: advance, now: 256})
	if len(ack) != 1 || ack[0].port != p || ack[0].data[4] != 0x81 {
		t.Fatal(ack)
	}
	for branch.due != 0 && branch.due <= 257 {
		step(&branch, event{kind: advance, now: branch.due})
	}
	step(&branch, event{receive, 257, p, ack[0].data[:]})
	if branch.change.retry != 0 {
		t.Fatal("TCA failed to cancel the retry")
	}
	wave := step(&root, event{kind: advance, now: 512})
	move(event{kind: advance, now: 512}, 0)
	if len(wave) != 2 || wave[1].port != q || wave[1].data[4] != 1 {
		t.Fatal(wave)
	}
	move(event{receive, 513, p, wave[1].data[:]}, 0)
	if !mixed.modes[0].classic || mixed.modes[1].classic || !mixed.clocks[1].flush || mixed.clocks[1].tcUntil != 1537 {
		t.Fatalf("expected isolated hold and downstream flush: %+v", mixed)
	}
	probe := move(event{mcheck, 514, p, nil}, 0)
	if mixed.modes[0].classic || mixed.clocks[0].epoch != 2 || len(probe) == 0 || probe[0].port != p || probe[0].data[4]&254 != 14 {
		t.Fatal("rapid probe missing", probe)
	}
}
