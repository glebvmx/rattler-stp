// SPDX-License-Identifier: Apache-2.0

package main

import "fmt"

// checkForest checks a settled snapshot. The fault schedule determines the
// physical cuts. Discover components from the remaining cables alone, then
// compare each to the shortest-path and forwarding-tree oracle. Queue and
// topology change deadlines are checked separately by the caller.
func checkForest(s timedNetwork, g *topology, down []bool) error {
	if len(down)*2 != len(g.to) || len(s.nodes) != len(g.initial) {
		return fmt.Errorf("forest dimensions disagree with the topology")
	}
	seen := make([]bool, len(s.nodes))
	for start := range g.initial {
		if seen[start] {
			continue
		}
		seen[start] = true
		nodes := []int{start}
		for i := 0; i < len(nodes); i++ {
			u := nodes[i]
			b := s.nodes[u]
			n := len(g.initial[u].ports)
			if b.id != g.initial[u].id || len(b.ports) != n || len(b.gates) != n || len(b.roles) != n {
				return fmt.Errorf("unexpected bridge or port layout at node %d", u)
			}
			for p, ch := range g.route[u] {
				config := g.initial[u].ports[p]
				if b.ports[p].id != config.id || b.ports[p].cost != config.cost {
					return fmt.Errorf("port configuration changed on %016x/%04x", b.id, config.id)
				}
				gate := b.gates[p]
				if down[ch/2] {
					if gate.phase != disabled || gate.learn || gate.forward || b.roles[p] != blocked {
						return fmt.Errorf("cut link %d still active on %016x/%04x", ch/2, b.id, b.ports[p].id)
					}
					continue
				}
				forwards := gate.phase == forwarding
				if (gate.phase != blocking && !forwards) || gate.learn != forwards || gate.forward != forwards {
					return fmt.Errorf("unsettled live port %016x/%04x", b.id, b.ports[p].id)
				}
				v := g.to[ch].node
				if !seen[v] {
					seen[v] = true
					nodes = append(nodes, v)
				}
			}
		}
		if err := checkComponent(s, g, down, nodes); err != nil {
			return fmt.Errorf("component %v: %w", nodes, err)
		}
	}
	return nil
}

func checkComponent(s timedNetwork, g *topology, down []bool, nodes []int) error {
	live := newTopology(len(nodes))
	snapshot := network{nodes: make([]bridge, len(nodes))}
	actions := make([][]bool, len(nodes))
	reverse := make(map[int]int)
	for i, u := range nodes {
		live.initial[i].id = g.initial[u].id
		b := s.nodes[u]
		got := bridge{id: b.id, root: b.root, cost: b.cost, parent: b.parent}
		for p, ch := range g.route[u] {
			if down[ch/2] {
				continue
			}
			// Allocate the two directions together. Each local port is
			// the destination of its reverse channel, even on crossed links.
			c, ok := reverse[ch]
			if !ok {
				c = len(live.to)
				live.to = append(live.to, endpoint{}, endpoint{})
				reverse[ch^1] = c + 1
			}
			live.to[c^1] = endpoint{i, len(live.route[i])}
			live.route[i] = append(live.route[i], c)
			// Compact slice offsets only. Keep the configured wire IDs and costs.
			live.initial[i].ports = append(live.initial[i].ports, g.initial[u].ports[p])
			got.ports = append(got.ports, b.ports[p])
			got.roles = append(got.roles, b.roles[p])
			actions[i] = append(actions[i], b.gates[p].forward)
		}
		snapshot.nodes[i] = got
	}
	return reference(live).verifyTree(live, snapshot, func(x endpoint) bool {
		return actions[x.node][x.port]
	})
}
