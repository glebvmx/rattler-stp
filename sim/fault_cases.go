// SPDX-License-Identifier: Apache-2.0

package main

import (
	"math/rand/v2"
	"slices"
)

type namedPlan struct {
	name string
	plan faultPlan
}

// The root's Hello at tick 7168 has TC clear. The next one, at tick
// 7680, carries TC as the designated port enters Forwarding. Both take
// one tick to reach the first neighbor.
const beforeTC = 14*helloTicks + 1

func faultExamples() []namedPlan {
	one := func(name, graph string, f fault) namedPlan {
		return namedPlan{name, faultPlan{Version: 1, Case: graph, Until: changes.until, Faults: []fault{f}}}
	}
	return []namedPlan{
		// On the chain the middle bridge sends a TCN at 7680. The root
		// defers the matching TCA until Hold expires at 7936.
		one("drop", "chain", fault{At: 7680 + holdTicks + 1, Kind: "drop", Target: 0}),
		one("duplicate", "chain", fault{At: 7681, Kind: "duplicate", Target: 1}),
		one("delay", "parallel", fault{At: beforeTC, Kind: "delay", Target: 0, Ticks: helloTicks + 64}),
		one("reorder", "pair", fault{At: beforeTC, Kind: "reorder", Target: 0}),
		one("restart", "diamond", fault{At: linkDown, Kind: "restart", Target: 0}),
		{"partition", faultPlan{
			Version: 1, Case: "chain", Until: linkDown + 128*helloTicks, Checks: []uint64{linkDown + 60*helloTicks},
			Faults: []fault{{At: linkDown, Kind: "partition", Target: 0, Ticks: 64 * helloTicks}},
		}},
		{"mixed", faultPlan{
			Version: 1, Case: "ring", Until: linkDown + 128*helloTicks, Checks: []uint64{linkDown + 60*helloTicks},
			Faults: []fault{
				{At: 1, Kind: "duplicate", Target: 3},
				{At: 6*helloTicks + 1, Kind: "delay", Target: 0, Ticks: 640},
				{At: beforeTC, Kind: "reorder", Target: 0},
				{At: 24*helloTicks + 1, Kind: "drop", Target: 11},
				// Isolate the root, then restart its neighbor with one disabled port.
				{At: linkDown, Kind: "partition", Target: 0, Ticks: 64 * helloTicks},
				{At: linkDown, Kind: "partition", Target: 5, Ticks: 64 * helloTicks},
				{At: linkDown + helloTicks, Kind: "restart", Target: 1},
			},
		}},
	}
}

// Vary interventions on the named fixtures. Restrict packet faults to
// known arrivals so a seed does not need a driver to generate its trace.
func randomFaultPlan(seed uint64) faultPlan {
	r := rand.New(rand.NewPCG(seed, 5))
	graphs := slices.DeleteFunc(examples(), func(f fixture) bool { return len(f.g.to) == 0 })
	graphs = append(graphs, fixture{"chain", chainTopology()})
	f := graphs[r.IntN(len(graphs))]
	root := f.g.route[0]
	rootChannel := func() int { return root[r.IntN(len(root))] }
	wave := func(n int) uint64 { return uint64(n)*helloTicks + 1 }

	// Every direction has a boot frame. Later packet faults use the
	// periodic root sends and leave enough time for a delayed FIFO to drain.
	first, other := "drop", "duplicate"
	if r.IntN(2) == 0 {
		first, other = other, first
	}
	early := fault{Kind: other, Target: rootChannel()}
	late := fault{Kind: "delay", Target: rootChannel(), Ticks: 1 + r.Uint64N(2*helloTicks)}
	if r.IntN(2) == 0 {
		early, late = late, early
	}
	early.At = wave(5 + r.IntN(5))
	late.At = wave(21 + r.IntN(9))
	cutAt := wave(38+r.IntN(10)) + 127
	p := faultPlan{
		Version: 1, Case: f.name, Until: cutAt + 144*helloTicks,
		Checks: []uint64{cutAt + 70*helloTicks},
		Faults: []fault{
			{At: 1, Kind: first, Target: r.IntN(len(f.g.to))},
			early,
			{At: beforeTC, Kind: "reorder", Target: rootChannel()},
			late,
		},
	}

	// Cut every link crossing a random nonempty split, including parallel
	// links. Each side may itself consist of several components.
	side := make([]bool, len(f.g.initial))
	for i := 1; i < len(side); i++ {
		side[i] = r.IntN(2) == 1
	}
	side[1+r.IntN(len(side)-1)] = true
	for ch := 0; ch < len(f.g.to); ch += 2 {
		if side[f.g.to[ch].node] != side[f.g.to[ch+1].node] {
			p.Faults = append(p.Faults, fault{At: cutAt, Kind: "partition", Target: ch / 2, Ticks: 72 * helloTicks})
		}
	}
	p.Faults = append(p.Faults, fault{
		At: cutAt + uint64(1+r.IntN(5))*helloTicks, Kind: "restart", Target: r.IntN(len(side)),
	})
	return p
}
