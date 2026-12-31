// SPDX-License-Identifier: Apache-2.0

package main

import (
	"reflect"
	"testing"
)

func TestReferenceTrace(t *testing.T) {
	const p = 0x8001
	b := liveBridge{rapidBridge: rapidBridge{bridge: bridge{id: 2, ports: []port{{id: p, cost: 4}}}}}
	b, tx, err := referenceLive(b, event{}, 0, false)
	if err != nil || len(tx) != 1 || tx[0].data != auditFrame(2, 0, 2, p, 0, 14) {
		t.Fatal(b, tx, err)
	}
	f := auditFrame(1, 0, 1, p, 5119, 14)
	before := liveObserved(nil, b)
	c, tx, err := referenceLive(b, event{receive, 4, p, f[:]}, 0, false)
	if err != nil || c.deadline != 5 || !c.gates[0].forward || !c.clocks[0].flush || len(tx) != 1 || tx[0].data != auditFrame(1, 0, 1, p, 5119, 121) {
		t.Fatal(c, tx, err)
	}
	if !reflect.DeepEqual(before, liveObserved(nil, b)) {
		t.Fatal("mutated input")
	}
	for _, e := range []event{{receive, 5, p, f[:]}, {advance, 6, 0, nil}, {receive, 4, p, f[:34]}} {
		got, tx, err := referenceLive(c, e, 0, false)
		if err != invalid || len(tx) != 0 || !reflect.DeepEqual(got, c) {
			t.Fatalf("rejected event %+v: %+v %v", e, got, err)
		}
	}
	c, _, err = referenceLive(c, event{kind: advance, now: 5}, 0, false)
	if err != nil || c.root != 2 || c.ports[0].present || c.gates[0].forward || !c.clocks[0].flush {
		t.Fatal(c, err)
	}
}
