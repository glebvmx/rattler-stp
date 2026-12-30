// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"slices"
	"testing"
)

func TestChangeWire(t *testing.T) {
	in := newChange(examples()[0].g.initial[1])
	b := newFSM(in.bridge)
	b.started, b.now, b.gates[0] = true, 7680, portGate{phase: forwarding}
	raw := b.appendTimedState(nil)
	offset := len(raw)
	// TC set, no root timer, retry at tick 8192, no acknowledgement
	// pending, one MAC learned at tick 7680 on port 0x8001.
	raw = append(raw, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 32, 0, 0, 1)
	raw = append(raw, 0, 0, 2, 0, 0, 0, 0, 9, 128, 1, 0, 0, 0, 0, 0, 0, 30, 0)
	stateSize := len(raw)
	raw = append(raw, 1, 1, 0, 0, 0, 0, 0, 0, 15, 0, 128, 1, 0, 0, 0, 128)
	raw = be.AppendUint64(raw, 8192)
	raw = be.AppendUint64(raw, b.id-1)
	raw = append(raw, 0, 0, 0, 3, 128, 1, rootPort, 0)
	got, tx, err := parseTimed(in, raw)
	if err != nil {
		t.Fatal(err)
	}
	c := got.change
	if !c.tc || c.until != 0 || c.retry != 8192 || c.ageing != 3840 || !slices.Equal(c.ack, []bool{false}) ||
		!slices.Equal(c.entries, []macEntry{{0x020000000009, 0x8001, 7680}}) ||
		!slices.Equal(tx, []action{{0x8001, bpdu{0, 0, 0, 128}}}) ||
		!bytes.Equal(got.appendTimedState(nil), raw[:stateSize]) {
		t.Fatalf("unexpected topology response %+v tx %v", c, tx)
	}
	for cut := range len(raw) {
		if _, _, err := parseTimed(in, raw[:cut]); err == nil {
			t.Fatalf("accepted response prefix of length %d", cut)
		}
	}
	for _, i := range []int{offset, offset + 17, offset + 18, stateSize + 15} {
		bad := bytes.Clone(raw)
		bad[i] = 2
		if _, _, err := parseTimed(in, bad); err == nil {
			t.Fatalf("accepted invalid field at %d", i)
		}
	}
}

func TestChangeChecks(t *testing.T) {
	b := newChange(examples()[0].g.initial[1])
	b.gates[0] = portGate{phase: forwarding, learn: true, forward: true}
	b.roles = []byte{designated}
	old := b
	old.change = &changeState{tc: true, ack: []bool{false}, entries: []macEntry{{0x020000000009, 0x8001, 0}}}
	b.change.ageing = 76800
	e := event{kind: advance, now: 3840}
	if err := checkChange(old, b, e, nil); err != nil {
		t.Fatal(err)
	}
	b.change.entries = slices.Clone(old.change.entries)
	if err := checkChange(old, b, e, nil); err == nil {
		t.Fatal("resurrected expired entry")
	}
	b.change.entries = nil
	e = event{receive, 3840, 0x8001, []byte{0, 0, 0, 128}}
	if err := checkChange(old, b, e, nil); err == nil {
		t.Fatal("lost pending TCA")
	}
	b.change.ack[0] = true
	if err := checkChange(old, b, e, nil); err != nil {
		t.Fatal(err)
	}
	if err := checkChange(old, b, e, []action{{0x8001, bpdu{}}}); err == nil {
		t.Fatal("lost TCA on send")
	}
}

func TestChangeSchedule(t *testing.T) {
	s := timedNetwork{nodes: []timedBridge{{due: 5}}, queues: [][]arrival{{{at: 5}}}, admin: []scheduled{{5, disable, 0}}}
	if got := s.choices(5); !slices.Equal(got, []scheduled{{5, advance, 0}}) {
		t.Fatal(got)
	}
	s.nodes[0].due = 6
	if got := s.choices(5); !slices.Equal(got, []scheduled{{5, receive, 0}}) {
		t.Fatal(got)
	}
	s.queues[0] = nil
	if got := s.choices(6); !slices.Equal(got, []scheduled{{5, disable, 0}}) {
		t.Fatal(got)
	}
}
