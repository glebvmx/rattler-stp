// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestReference(t *testing.T) {
	cases := map[string]struct {
		dist   []uint64
		parent []int
	}{
		"pair":      {[]uint64{0, 3}, []int{-1, 0}},
		"parallel":  {[]uint64{0, 4}, []int{-1, 1}},
		"triangle":  {[]uint64{0, 4, 4}, []int{-1, 0, 1}},
		"ring":      {[]uint64{0, 1, 2, 3, 2, 1}, []int{-1, 0, 0, 0, 1, 1}},
		"diamond":   {[]uint64{0, 2, 3, 7}, []int{-1, 0, 0, 1}},
		"redundant": {[]uint64{0, 2, 3}, []int{-1, 1, 0}},
		"isolated":  {[]uint64{0}, []int{-1}},
	}
	for _, f := range examples() {
		o := reference(f.g)
		want := cases[f.name]
		if o.root != 0 || !slices.Equal(o.dist, want.dist) || !slices.Equal(o.parent, want.parent) {
			t.Errorf("%s: got %+v, want %+v", f.name, o, want)
		}
	}
}

func TestVerifyTriangle(t *testing.T) {
	g := examples()[2].g
	o := reference(g)
	s := network{nodes: slices.Clone(g.initial)}
	for i := range s.nodes {
		s.nodes[i].root = g.initial[0].id
	}
	s.nodes[0].roles = []byte{designated, designated}
	s.nodes[1].cost, s.nodes[1].parent = 4, 0x8001
	s.nodes[1].roles = []byte{rootPort, designated}
	s.nodes[2].cost, s.nodes[2].parent = 4, 0x8002
	s.nodes[2].roles = []byte{blocked, rootPort}
	if err := o.verify(g, s); err != nil {
		t.Fatal(err)
	}
	s.nodes[2].roles[0] = designated
	if o.verify(g, s) == nil {
		t.Fatal("accepted two designated ports")
	}
	s.nodes[1].roles[1] = blocked
	if o.verify(g, s) == nil {
		t.Fatal("accepted wrong designated endpoint")
	}
}

func TestWire(t *testing.T) {
	b := examples()[0].g.initial[0]
	raw := b.appendState(nil)
	raw = be.AppendUint64(raw, b.id)
	raw = be.AppendUint32(raw, 0)
	raw = be.AppendUint16(raw, 0)
	raw = append(raw, designated, 1, 0x80, 1)
	raw = append(raw, initialFrame[:]...)
	next, tx, err := parseStep(b, raw)
	if err != nil || next.root != b.id || !slices.Equal(tx, []action{{0x8001, initialFrame}}) {
		t.Fatalf("unexpected start result %+v %v %v", next, tx, err)
	}
	for cut := range len(raw) {
		if _, _, err := parseStep(b, raw[:cut]); err == nil {
			t.Fatalf("accepted truncated response with %d bytes", cut)
		}
	}
}

// Hand-written network-order vectors, independent of the Rattler encoder.
var initialFrame = bpdu{
	0, 0, 0, 0, 0,
	0x80, 0, 2, 0, 0, 0, 0, 1,
	0, 0, 0, 0,
	0x80, 0, 2, 0, 0, 0, 0, 1,
	0x80, 1, 0, 0, 0x14, 0, 2, 0, 0x0f, 0,
}

var sample = bpdu{
	0, 0, 0, 0, 0x81,
	0x10, 0, 0x02, 0x11, 0x22, 0x33, 0x44, 0x55,
	1, 2, 3, 4,
	0x20, 0, 0x06, 0xaa, 0xbb, 0xcc, 0xdd, 0xee,
	0x45, 0x67, 1, 0x80, 0x14, 0, 2, 0, 0x0f, 0,
}

func checkCodec(t *testing.T, d *driver) {
	b := examples()[0].g.initial[0]
	_, tx, err := d.step(b, event{kind: start})
	if err != nil || !slices.Equal(tx, []action{{0x8001, initialFrame}}) {
		t.Fatalf("unexpected initial frame %v, err %v", tx, err)
	}
	extended := append(bytes.Clone(sample[:]), 0xfa, 0xce)
	extended[2], extended[4] = 7, 0xff
	for _, frame := range [][]byte{sample[:], extended} {
		raw, err := d.call(b, event{canonicalize, 1, 0x8001, frame})
		if err != nil || !bytes.Equal(raw, sample[:]) {
			t.Fatalf("canonicalization returned %x, err %v", raw, err)
		}
	}
	reject := func(frame []byte) {
		t.Helper()
		for _, kind := range []byte{canonicalize, receive} {
			if _, err := d.call(b, event{kind, 2, 0x8001, frame}); !errors.Is(err, invalid) {
				t.Fatalf("kind %d expected invalid for %x, got %v", kind, frame, err)
			}
		}
	}
	for cut := range frameLen {
		reject(sample[:cut])
	}
	for _, edit := range []struct {
		offset int
		value  byte
	}{{0, 1}, {1, 1}, {3, 0x80}, {3, 2}, {26, 0}, {27, 21}} {
		bad := sample
		bad[edit.offset] = edit.value
		reject(bad[:])
	}
	expired := sample
	expired[27], expired[28] = expired[29], expired[30]
	reject(expired[:])
}

func checkTie(t *testing.T, d *driver) {
	// Identical sender and sender port on two ingress ports force the
	// fifth tie-break. The lower full Port ID has the higher port number.
	b := bridge{id: 0x8000020000000002, ports: []port{{id: 0x4022, cost: 4}, {id: 0x8001, cost: 4}}}
	first, tx, err := d.step(b, event{receive, 1, 0x8001, sample[:]})
	if err != nil || first.parent != 0x8001 || len(tx) != 1 || tx[0].port != 0x4022 {
		t.Fatalf("first receive %+v, tx %v, err %v", first, tx, err)
	}
	second, tx, err := d.step(first, event{receive, 2, 0x4022, sample[:]})
	if err != nil || second.root != 0x1000021122334455 || second.cost != 0x01020308 ||
		second.parent != 0x4022 || !slices.Equal(second.roles, []byte{rootPort, blocked}) || len(tx) != 0 {
		t.Fatalf("wrong local port tie-break %+v, tx %v, err %v", second, tx, err)
	}
	same, tx, err := d.step(second, event{receive, math.MaxUint64, 0x4022, sample[:]})
	if err != nil || !reflect.DeepEqual(second, same) || len(tx) != 0 {
		t.Fatalf("duplicate changed state %+v, tx %v, err %v", same, tx, err)
	}
}

func checkConfiguration(t *testing.T, d *driver) {
	b := examples()[0].g.initial[0]
	if _, err := d.call(b, event{receive, 1, 0x8002, sample[:]}); !errors.Is(err, invalid) {
		t.Fatalf("unknown ingress returned %v", err)
	}
	for _, ports := range [][]port{
		{{id: 0x8001, cost: 0}},
		{{id: 0x8000, cost: 1}},
		{{id: 0x8002, cost: 1}, {id: 0x8001, cost: 1}},
		{{id: 0x4001, cost: 1}, {id: 0x8001, cost: 1}},
	} {
		b.ports = ports
		if _, err := d.call(b, event{kind: start}); !errors.Is(err, invalid) {
			t.Fatalf("invalid ports %v returned %v", ports, err)
		}
	}
}

func checkOverflow(t *testing.T, d *driver) {
	b := bridge{id: 0x8000020000000002, ports: []port{{id: 0x8001, cost: 4}}}
	f := sample
	f[13], f[14], f[15], f[16] = 0xff, 0xff, 0xff, 0xfb
	ok, _, err := d.step(b, event{receive, 1, 0x8001, f[:]})
	if err != nil || ok.cost != math.MaxUint32 {
		t.Fatalf("exact maximum rejected or corrupted %+v, err %v", ok, err)
	}
	f[16]++
	next, tx, err := d.step(b, event{receive, 2, 0x8001, f[:]})
	if !errors.Is(err, overflow) || !reflect.DeepEqual(next, b) || len(tx) != 0 {
		t.Fatalf("expected overflow without transition, got %+v, tx %v, err %v", next, tx, err)
	}
}

func TestRattler(t *testing.T) {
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
	t.Run("codec", func(t *testing.T) { checkCodec(t, d) })
	t.Run("configuration", func(t *testing.T) { checkConfiguration(t, d) })
	t.Run("local_tie", func(t *testing.T) { checkTie(t, d) })
	t.Run("overflow", func(t *testing.T) { checkOverflow(t, d) })
	t.Run("budget", func(t *testing.T) {
		_, err := search(d, examples()[0], 1)
		if err == nil || !strings.Contains(err.Error(), "budget") || !strings.Contains(err.Error(), "-replay") {
			t.Fatalf("expected budget failure with witness, got %v", err)
		}
	})
	t.Run("networks", func(t *testing.T) {
		if err := run(d, "", "", 100000, 1000, 1); err != nil {
			t.Fatal(err)
		}
	})
}
