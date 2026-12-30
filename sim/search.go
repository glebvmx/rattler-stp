// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
)

// The key includes all retained records, observations and ordered queues.
// Time does not affect the static model. Channel lengths make the encoding
// injective for this fixed graph, with no hash collisions to consider.
func (s network) key() string {
	var raw []byte
	for _, b := range s.nodes {
		raw = b.appendState(raw)
		raw = be.AppendUint64(raw, b.root)
		raw = be.AppendUint32(raw, b.cost)
		raw = be.AppendUint16(raw, b.parent)
		raw = append(raw, b.roles...)
	}
	for _, q := range s.queues {
		raw = be.AppendUint64(raw, uint64(len(q)))
		for _, f := range q {
			raw = append(raw, f[:]...)
		}
	}
	return string(raw)
}

type vertex struct {
	state network
	prev  int
	via   delivery
	depth int
}

func history(vertices []vertex, v int) []delivery {
	var trace []delivery
	for vertices[v].prev >= 0 {
		trace = append(trace, vertices[v].via)
		v = vertices[v].prev
	}
	slices.Reverse(trace)
	return trace
}

func witness(name string, trace []delivery, err error) error {
	ids := make([]string, len(trace))
	for i, h := range trace {
		ids[i] = strconv.Itoa(h.ch)
	}
	return fmt.Errorf("%w (replay with -case %s -replay %s)", err, name, strings.Join(ids, ","))
}

type stats struct {
	states, transitions, terminals, maxDepth int
}

// Start all bridges before the first delivery. For each reachable state
// enumerate every nonempty directed FIFO, including stale messages.
// A cycle would require a regression of some bridge's (root, cost) pair
// or a transmission without improvement. apply rejects both conditions,
// so every path through the fully explored finite graph must terminate.
func search(d *driver, f fixture, budget int) (stats, error) {
	var result stats
	if budget < 1 {
		return result, fmt.Errorf("state budget must be positive")
	}
	initial, err := f.g.boot(d)
	if err != nil {
		return result, err
	}
	o := reference(f.g)
	vertices := []vertex{{state: initial, prev: -1}}
	seen := map[string]bool{initial.key(): true}
	result.states = 1
	for i := 0; i < len(vertices); i++ {
		v := vertices[i]
		choices := v.state.enabled()
		if len(choices) == 0 {
			result.terminals++
			trace := history(vertices, i)
			if err := o.verify(f.g, v.state); err != nil {
				return result, witness(f.name, trace, err)
			}
			if err := f.g.replay(d, v.state, trace); err != nil {
				return result, witness(f.name, trace, err)
			}
		}
		for _, ch := range choices {
			child := v.state.clone()
			step, err := f.g.deliver(d, child, ch, uint64(v.depth+1))
			result.transitions++
			if err != nil {
				return result, witness(f.name, append(history(vertices, i), step), err)
			}
			key := child.key()
			if seen[key] {
				continue
			}
			if len(vertices) >= budget {
				err := fmt.Errorf("incomplete search, state budget %d exhausted", budget)
				return result, witness(f.name, append(history(vertices, i), step), err)
			}
			seen[key] = true
			vertices = append(vertices, vertex{child, i, step, v.depth + 1})
			result.states++
			result.maxDepth = max(result.maxDepth, v.depth+1)
		}
	}
	if result.terminals == 0 {
		return result, fmt.Errorf("no quiescent state")
	}
	return result, nil
}

// A nil schedule selects a seeded random order, or the lowest available
// channel when no generator is supplied. A supplied prefix is followed
// exactly before the deterministic continuation.
func simulate(d *driver, g *topology, r *rand.Rand, schedule []int) (int, error) {
	s, err := g.boot(d)
	if err != nil {
		return 0, err
	}
	var trace []delivery
	for {
		choices := s.enabled()
		n := len(trace)
		if len(choices) == 0 {
			if n < len(schedule) {
				return n, fmt.Errorf("schedule continues past quiescence at step %d", n)
			}
			break
		}
		if n == 100000 {
			return n, fmt.Errorf("delivery bound exhausted")
		}
		ch := choices[0]
		if n < len(schedule) {
			ch = schedule[n]
			if !slices.Contains(choices, ch) {
				return n, fmt.Errorf("channel %d unavailable at step %d, enabled %v", ch, n, choices)
			}
		} else if r != nil {
			ch = choices[r.IntN(len(choices))]
		}
		h, err := g.deliver(d, s, ch, uint64(n+1))
		if err != nil {
			return n, fmt.Errorf("delivery %d on channel %d: %w", n, ch, err)
		}
		trace = append(trace, h)
	}
	if err := reference(g).verify(g, s); err != nil {
		return len(trace), err
	}
	return len(trace), g.replay(d, s, trace)
}

func randomCases(d *driver, count int, seed uint64) (int, error) {
	total := 0
	for i := range count {
		k := seed + uint64(i)
		r := rand.New(rand.NewPCG(k, 1))
		n, err := simulate(d, randomTopology(r), r, nil)
		if err != nil {
			return total, fmt.Errorf("replay with -random 1 -seed %d: %w", k, err)
		}
		total += n
	}
	return total, nil
}
