// SPDX-License-Identifier: Apache-2.0

package main

import (
	"cmp"
	"fmt"
	"math"
	"slices"
)

// The oracle sees the static graph only. Dijkstra runs outwards from the
// lowest bridge ID using the receiving endpoint's cost in each direction.
type oracle struct {
	root int
	dist []uint64
	// parent is the local port index, or -1 for the root.
	parent []int
}

func reference(g *topology) oracle {
	n := len(g.initial)
	o := oracle{dist: make([]uint64, n), parent: make([]int, n)}
	for i, b := range g.initial {
		if b.id < g.initial[o.root].id {
			o.root = i
		}
		o.dist[i] = math.MaxUint64
		o.parent[i] = -1
	}
	o.dist[o.root] = 0
	done := make([]bool, n)
	for range n {
		u := -1
		for i := range g.initial {
			if !done[i] && (u == -1 || o.dist[i] < o.dist[u]) {
				u = i
			}
		}
		if o.dist[u] == math.MaxUint64 {
			break
		}
		done[u] = true
		for _, ch := range g.route[u] {
			x := g.to[ch]
			v := x.node
			candidate := o.dist[u] + uint64(g.initial[v].ports[x.port].cost)
			if candidate < o.dist[v] || candidate == o.dist[v] && g.prefer(v, x.port, o.parent[v]) {
				o.dist[v], o.parent[v] = candidate, x.port
			}
		}
	}
	return o
}

// Equal shortest paths are resolved by sender bridge, sender port, then
// local port. No received advertisement or driver output enters this order.
func (g *topology) prefer(v, a, b int) bool {
	x, y := g.to[g.route[v][a]], g.to[g.route[v][b]]
	u, w := g.initial[x.node], g.initial[y.node]
	return cmp.Or(
		cmp.Compare(u.id, w.id),
		cmp.Compare(u.ports[x.port].id, w.ports[y.port].id),
		cmp.Compare(g.initial[v].ports[a].id, g.initial[v].ports[b].id),
	) < 0
}

func (o oracle) verify(g *topology, s network) error {
	return o.verifyTree(g, s, func(x endpoint) bool {
		return s.nodes[x.node].roles[x.port] != blocked
	})
}

// At an FSM horizon use the actual forwarding actions. For earlier role
// snapshots, use the candidate tree implied by the election.
func (o oracle) verifyTree(g *topology, s network, active func(endpoint) bool) error {
	if len(s.enabled()) != 0 {
		return fmt.Errorf("network still has pending deliveries")
	}
	root := g.initial[o.root].id
	roots := 0
	for i, b := range s.nodes {
		if b.id == b.root {
			roots++
		}
		var want uint16
		if p := o.parent[i]; p >= 0 {
			want = g.initial[i].ports[p].id
		}
		if b.root != root || uint64(b.cost) != o.dist[i] || b.parent != want {
			return fmt.Errorf("bridge %016x reports (%016x,%d,%04x), want (%016x,%d,%04x)",
				b.id, b.root, b.cost, b.parent, root, o.dist[i], want)
		}
		for p, role := range b.roles {
			if (role == rootPort) != (p == o.parent[i]) || role > designated {
				return fmt.Errorf("unexpected role %d on %016x/%04x", role, b.id, b.ports[p].id)
			}
		}
	}
	if roots != 1 {
		return fmt.Errorf("%d self-elected roots", roots)
	}

	// Build the actual forwarding graph, including parallel edges, and
	// check it independently of the shortest-path predecessor relation.
	adj := make([][]int, len(s.nodes))
	links := 0
	for ch := 0; ch < len(g.to); ch += 2 {
		x, y := g.to[ch], g.to[ch+1]
		a, b := s.nodes[x.node], s.nodes[y.node]
		rx, ry := a.roles[x.port], b.roles[y.port]
		if (rx == designated) == (ry == designated) {
			return fmt.Errorf("link %d has roles %d and %d, want one designated", ch/2, rx, ry)
		}
		better := cmp.Or(cmp.Compare(o.dist[x.node], o.dist[y.node]), cmp.Compare(a.id, b.id)) < 0
		if better != (rx == designated) {
			return fmt.Errorf("wrong designated endpoint on link %d", ch/2)
		}
		fx, fy := active(x), active(y)
		if fx != (rx != blocked) || fy != (ry != blocked) {
			return fmt.Errorf("link %d has unsettled forwarding actions", ch/2)
		}
		if fx && fy {
			adj[x.node] = append(adj[x.node], y.node)
			adj[y.node] = append(adj[y.node], x.node)
			links++
		}
	}
	seen := make([]bool, len(adj))
	seen[o.root] = true
	q := []int{o.root}
	for i := 0; i < len(q); i++ {
		for _, v := range adj[q[i]] {
			if !seen[v] {
				seen[v] = true
				q = append(q, v)
			}
		}
	}
	// For an undirected multigraph these conditions characterize a tree.
	if len(q) != len(adj) || links != len(adj)-1 {
		return fmt.Errorf("forwarding graph reaches %d/%d bridges with %d links", len(q), len(adj), links)
	}
	return nil
}

// Reapplying every delivered frame to the quiescent state must preserve
// both the stored advertisements and every observable output, with no TX.
func (g *topology) replay(d *driver, s network, history []delivery) error {
	for i, h := range history {
		x := g.to[h.ch]
		b := s.nodes[x.node]
		e := event{receive, uint64(len(history) + i + 1), b.ports[x.port].id, h.data[:]}
		next, tx, err := d.step(b, e)
		if err != nil {
			return fmt.Errorf("replay delivery %d: %w", i, err)
		}
		if len(tx) != 0 || next.root != b.root || next.cost != b.cost || next.parent != b.parent ||
			!slices.Equal(next.ports, b.ports) || !slices.Equal(next.roles, b.roles) {
			return fmt.Errorf("replay delivery %d changed %016x or produced a transmission", i, b.id)
		}
	}
	return nil
}
