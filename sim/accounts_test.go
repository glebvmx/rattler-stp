// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"math"
	"math/big"
	"math/rand/v2"
	"testing"
)

func TestAccounts(t *testing.T) {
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
	// Snapshot safety does not cover forwarding during startup. A policy
	// that enabled all Designated ports would activate the entire triangle.
	for _, f := range examples() {
		if f.name != "triangle" {
			continue
		}
		s, err := f.g.boot(d)
		if err != nil {
			t.Fatal(err)
		}
		active := 0
		for _, b := range s.nodes {
			if b.parent != 0 {
				t.Fatal("unexpected startup parent")
			}
			for _, role := range b.roles {
				if role == designated {
					active++
				}
			}
		}
		if active != 6 {
			t.Fatalf("triangle has %d designated endpoints at boot", active)
		}
	}
	const opcode = 7
	call := func(data []byte) ([]byte, error) {
		return d.call(bridge{}, event{kind: opcode, data: data})
	}
	for n := 0; n <= 43; n++ {
		if n == 42 {
			continue
		}
		if _, err := call(make([]byte, n)); !errors.Is(err, invalid) {
			t.Fatalf("payload length %d: %v", n, err)
		}
	}

	// Compare exact potentials directly. The other bridges' terms cancel.
	nat := func(n uint64) *big.Int { return new(big.Int).SetUint64(n) }
	phi := func(root uint64, cost uint32, queued uint64) *big.Int {
		v := new(big.Int).Lsh(nat(root), 32)
		v.Add(v, nat(uint64(cost)))
		v.Lsh(v, 8)
		return v.Add(v, nat(queued))
	}
	check := func(a uint64, b uint32, x uint64, y uint32, before, after uint64, sent uint16) {
		t.Helper()
		data := be.AppendUint64(nil, a)
		data = be.AppendUint32(data, b)
		data = be.AppendUint64(data, x)
		data = be.AppendUint32(data, y)
		data = be.AppendUint64(data, before)
		data = be.AppendUint64(data, after)
		data = be.AppendUint16(data, sent)
		left := new(big.Int).Add(nat(after), nat(1))
		right := new(big.Int).Add(nat(before), nat(uint64(sent)))
		want := before > 0 && sent <= 255 && left.Cmp(right) == 0 &&
			phi(x, y, after).Cmp(phi(a, b, before)) < 0
		got, err := call(data)
		if err != nil || len(got) != 1 || got[0] != boolByte(want) {
			t.Fatalf("accounts %x: got %x, %v, want %t", data, got, err, want)
		}
	}
	const maxQ = math.MaxUint64
	check(1, 0, 0, math.MaxUint32, 1, 255, 255)
	check(2, 0, 0, 0, 1, 256, 256)
	check(1, 0, 0, 0, 0, 0, 1)
	check(1, 0, 0, 0, maxQ, 0, 2)
	check(maxQ, 1, maxQ, 0, maxQ, maxQ, 1)
	check(0, 0, 0, 0, 1, 0, 0)
	check(0, 0, 0, 0, 1, 1, 1)
	check(0, math.MaxUint32, 1, 0, 1, 0, 0)

	r := rand.New(rand.NewPCG(6, 1))
	for i := range 1024 {
		a, b := r.Uint64(), r.Uint32()
		x, y := r.Uint64(), r.Uint32()
		q, k := 1+r.Uint64N(maxQ-255), uint16(r.Uint32N(256))
		after := q - 1 + uint64(k)
		switch i % 4 {
		case 0:
			x = a
		case 1:
			x, y, k, after = a, b, 0, q-1
		case 2:
			after++
		}
		check(a, b, x, y, q, after, k)
	}
}
