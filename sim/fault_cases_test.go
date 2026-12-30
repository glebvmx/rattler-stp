// SPDX-License-Identifier: Apache-2.0

package main

import (
	"reflect"
	"slices"
	"testing"
)

func TestFaultExamples(t *testing.T) {
	var names []string
	for _, x := range faultExamples() {
		names = append(names, x.name)
		if x.name != "mixed" && (len(x.plan.Faults) != 1 || x.plan.Faults[0].Kind != x.name) {
			t.Fatalf("%s: %v", x.name, x.plan.Faults)
		}
	}
	want := []string{"drop", "duplicate", "delay", "reorder", "restart", "partition", "mixed"}
	if !slices.Equal(names, want) {
		t.Fatalf("examples %v, want %v", names, want)
	}
}

func TestRandomFaultPlan(t *testing.T) {
	graphs := map[string]*topology{"chain": chainTopology()}
	for _, f := range examples() {
		if f.name != "isolated" {
			graphs[f.name] = f.g
		}
	}
	seen := make(map[string]bool)
	for seed := uint64(1); seed <= 256; seed++ {
		p := randomFaultPlan(seed)
		if !reflect.DeepEqual(p, randomFaultPlan(seed)) {
			t.Fatalf("seed %d diverged", seed)
		}
		g := graphs[p.Case]
		if g == nil || len(p.Checks) != 1 || p.Checks[0] >= p.Until || p.Until > 200000 {
			t.Fatalf("seed %d: unexpected plan %+v", seed, p)
		}
		seen[p.Case] = true
		down := make([]bool, len(g.to)/2)
		var prior uint64
		counts := make(map[string]int)
		for _, f := range p.Faults {
			if f.At < prior || f.At < 1 || f.At >= p.Checks[0] {
				t.Fatalf("seed %d: bad timing %+v", seed, f)
			}
			prior = f.At
			counts[f.Kind]++
			switch f.Kind {
			case "partition":
				if down[f.Target] || f.At+f.Ticks <= p.Checks[0] || f.At+f.Ticks >= p.Until {
					t.Fatalf("seed %d: cut does not span checkpoint %+v", seed, f)
				}
				down[f.Target] = true
			case "restart":
				if counts["partition"] == 0 || f.Target < 0 || f.Target >= len(g.initial) {
					t.Fatalf("seed %d: expected restart during split %+v", seed, f)
				}
			default:
				if f.At%helloTicks != 1 || f.Target < 0 || f.Target >= len(g.to) ||
					f.At > 1 && !slices.Contains(g.route[0], f.Target) {
					t.Fatalf("seed %d: not a boot or root packet %+v", seed, f)
				}
			}
		}
		for _, kind := range []string{"drop", "duplicate", "delay", "reorder", "restart"} {
			if counts[kind] != 1 {
				t.Fatalf("seed %d: %v", seed, counts)
			}
		}
		// Check the cut from the physical cables, including alternate paths.
		reached := []int{0}
		for i := 0; i < len(reached); i++ {
			for _, ch := range g.route[reached[i]] {
				v := g.to[ch].node
				if !down[ch/2] && !slices.Contains(reached, v) {
					reached = append(reached, v)
				}
			}
		}
		if len(reached) == len(g.initial) {
			t.Fatalf("seed %d: cut left graph connected", seed)
		}
	}
	if len(seen) != len(graphs) {
		t.Fatalf("incomplete graph coverage %v", seen)
	}
}
