// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

// Hand-written observations for the component checks. Blocked ports in
// these fixtures are disabled unless explicitly set to Blocking.
func forestNode(config bridge, root uint64, cost uint32, roles ...byte) timedBridge {
	b := newChange(config)
	b.root, b.cost, b.roles = root, cost, roles
	for p, role := range roles {
		if role == rootPort {
			b.parent = b.ports[p].id
		}
		if role == blocked {
			b.gates[p] = portGate{phase: disabled}
		} else {
			b.gates[p] = portGate{phase: forwarding, learn: true, forward: true}
		}
	}
	return b
}

func TestFaultForest(t *testing.T) {
	// Cut 0--1 and 2--3. Bridge 0 stands alone. The lower ID on
	// 1--2 is at node 2, and node 1 must use its second port.
	g := newTopology(5)
	g.connect(0, 1, 11, 12)
	g.connect(1, 2, 13, 14)
	g.connect(2, 3, 15, 16)
	g.connect(3, 4, 17, 18)
	v := g.initial
	v[1].id, v[2].id = v[2].id, v[1].id
	down := []bool{true, false, true, false}
	state := func() timedNetwork {
		return timedNetwork{nodes: []timedBridge{
			forestNode(v[0], v[0].id, 0, blocked),
			forestNode(v[1], v[2].id, 13, blocked, rootPort),
			forestNode(v[2], v[2].id, 0, designated, blocked),
			forestNode(v[3], v[3].id, 0, blocked, designated),
			forestNode(v[4], v[3].id, 18, rootPort),
		}}
	}
	if err := checkForest(state(), g, down); err != nil {
		t.Fatal(err)
	}
	if checkForest(state(), g, down[:3]) == nil {
		t.Fatal("accepted incomplete link mask")
	}
	for _, tc := range []struct {
		name string
		edit func([]timedBridge)
	}{
		{"isolated", func(b []timedBridge) { b[0].root = v[2].id }},
		{"cut_role", func(b []timedBridge) { b[1].roles[0] = designated }},
		{"cut_phase", func(b []timedBridge) { b[0].gates[0].phase = blocking }},
		{"cut_learn", func(b []timedBridge) { b[2].gates[1].learn = true }},
		{"cut_forward", func(b []timedBridge) { b[3].gates[0].forward = true }},
		{"port_number", func(b []timedBridge) { b[1].parent = 0x8001 }},
		{"stale_root", func(b []timedBridge) { b[4].root = v[0].id }},
		{"cost_direction", func(b []timedBridge) { b[4].cost = 17 }},
		{"unsettled", func(b []timedBridge) { b[3].gates[1] = portGate{phase: listening} }},
		{"disconnected", func(b []timedBridge) { b[4].gates[0] = portGate{phase: blocking} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := state()
			tc.edit(s.nodes)
			if checkForest(s, g, down) == nil {
				t.Fatal("accepted invalid forest")
			}
		})
	}
}

func TestFaultCrossedLinks(t *testing.T) {
	g := examples()[1].g
	v := g.initial
	s := timedNetwork{nodes: []timedBridge{
		forestNode(v[0], v[0].id, 0, designated, designated),
		forestNode(v[1], v[0].id, 4, blocked, rootPort),
	}}
	s.nodes[1].gates[0].phase = blocking
	down := []bool{false, false}
	if err := checkForest(s, g, down); err != nil {
		t.Fatal(err)
	}
	s.nodes[1].gates[0] = portGate{phase: forwarding, learn: true, forward: true}
	if checkForest(s, g, down) == nil {
		t.Fatal("accepted parallel forwarding cycle")
	}
	down[1] = true
	s.nodes[0] = forestNode(v[0], v[0].id, 0, designated, blocked)
	s.nodes[1] = forestNode(v[1], v[0].id, 4, blocked, rootPort)
	if err := checkForest(s, g, down); err != nil {
		t.Fatal(err)
	}
}
