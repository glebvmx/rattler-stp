// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

func TestSegment(t *testing.T) {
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
	step := func(b rapidBridge, e event) (rapidBridge, []rapidAction) {
		t.Helper()
		c, tx, err := d.rapidStep(b, e)
		if err != nil {
			t.Fatalf("bridge %d input %+v: %v", b.id, e, err)
		}
		active := 0
		for i, g := range c.gates {
			if g.learn || g.forward {
				active++
				if c.parent == 0 && i != 0 || c.parent != 0 && c.ports[i].id != c.parent {
					t.Fatalf("wrong attachment %+v", c)
				}
			}
		}
		if active > 1 {
			t.Fatalf("two active attachments %+v", c)
		}
		for _, f := range tx {
			if f.data[4] != 12 {
				t.Fatalf("rapid shortcut %x", f)
			}
		}
		return c, tx
	}
	var nodes [3]rapidBridge
	var offers [3][36]byte
	for i := range nodes {
		b := rapidBridge{shared: true, multiple: true, bridge: bridge{id: uint64(i + 1), ports: []port{{id: p, cost: 7}, {id: q, cost: 3}}}}
		c, tx := step(b, event{})
		if len(tx) != 1 || tx[0].port != p {
			t.Fatal(tx)
		}
		nodes[i], offers[i] = c, tx[0].data
	}
	// For each bridge there are five potential deliveries: its own
	// advertisement on q and two neighbors on both p and q.
	probes := 0
	for i, startState := range nodes {
		var rx []event
		for j := range offers {
			for _, id := range []uint16{p, q} {
				if i != j || id != p {
					rx = append(rx, event{receive, 0, id, offers[j][:]})
				}
			}
		}
		var visit func(rapidBridge, int)
		visit = func(b rapidBridge, mask int) {
			probes++
			x, _ := step(b, event{kind: advance, now: 3840})
			x, _ = step(x, event{kind: advance, now: 7680})
			if mask == 31 {
				active := 0
				if i != 0 {
					active = 1
				}
				if x.root != 1 || !x.gates[active].forward {
					t.Fatalf("not converged %+v", x)
				}
			}
			for j, e := range rx {
				if mask&(1<<j) == 0 {
					next, _ := step(b, e)
					visit(next, mask|1<<j)
				}
			}
		}
		visit(startState, 0)
	}
	if probes != 978 {
		t.Fatal(probes)
	}
	// A cheaper path appears on the redundant port after the first opened.
	b, _ := step(nodes[2], event{receive, 0, p, offers[0][:]})
	for _, tick := range []uint64{3840, 7680} {
		b, _ = step(b, event{kind: advance, now: tick})
	}
	if !b.gates[0].forward {
		t.Fatal(b)
	}
	b, _ = step(b, event{receive, 7681, q, offers[0][:]})
	if b.gates[0].learn || b.gates[1].learn || b.parent != q {
		t.Fatal(b)
	}
	for _, tick := range []uint64{11521, 15361} {
		b, _ = step(b, event{kind: advance, now: tick})
	}
	if !b.gates[1].forward {
		t.Fatal(b)
	}
}
