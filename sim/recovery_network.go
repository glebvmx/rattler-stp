// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
)

// The cable index distinguishes parallel edges. Conducts in Cut.antt
// requires physical presence and forwarding permission at both ends.
func conducts(s liveNetwork, link int) bool {
	x, y := s.g.to[2*link], s.g.to[2*link+1]
	return !s.down[link] && s.nodes[x.node].gates[x.port].forward && s.nodes[y.node].gates[y.port].forward
}

type recoveryCut struct {
	failed, spare int
	base          []bool
}

// Freeze the pre-cut tree minus one conducting cable. Component labels
// are computed solely from these base edges, never from subsequent roles.
func freezeRecovery(s liveNetwork, failed int) (recoveryCut, error) {
	c := recoveryCut{failed: failed, spare: -1, base: make([]bool, len(s.down))}
	if failed < 0 || failed >= len(s.down) || !conducts(s, failed) {
		return c, fmt.Errorf("link %d is not conducting before cut", failed)
	}
	side := make([]int, len(s.nodes))
	for i := range side {
		side[i] = i
	}
	ends := func(e int) (int, int) {
		return side[s.g.to[2*e].node], side[s.g.to[2*e+1].node]
	}
	for e, down := range s.down {
		if down {
			return c, fmt.Errorf("link %d already down", e)
		}
		if e == failed {
			continue
		}
		if !conducts(s, e) {
			if c.spare >= 0 {
				return c, fmt.Errorf("multiple spare cables")
			}
			c.spare = e
			continue
		}
		// Merging distinct components establishes Forest and Internal.
		a, b := ends(e)
		if a == b {
			return c, fmt.Errorf("base cycle at link %d", e)
		}
		c.base[e] = true
		for i, label := range side {
			if label == b {
				side[i] = a
			}
		}
	}
	if c.spare < 0 {
		return c, fmt.Errorf("no spare cable")
	}
	if a, b := ends(failed); a == b {
		return c, fmt.Errorf("failed cable did not split the tree")
	}
	left, right := ends(c.spare)
	if left == right {
		return c, fmt.Errorf("spare %d does not cross the cut", c.spare)
	}
	// Anchored requires every member to reach a spare endpoint in base.
	for i, label := range side {
		if label != left && label != right {
			return c, fmt.Errorf("node %d has no base path to the spare", i)
		}
	}
	return c, nil
}

// Allowed is a subset check throughout recovery. The stronger restoration
// premise of connected is required only at the final observation.
func (c recoveryCut) observe(s liveNetwork) (bool, error) {
	full := true
	for e, down := range s.down {
		if down != (e == c.failed) {
			return false, fmt.Errorf("physical cut changed on link %d", e)
		}
		if conducts(s, e) {
			if !c.base[e] && e != c.spare {
				return false, fmt.Errorf("unexpected conducting link %d", e)
			}
		} else if !down {
			full = false
		}
	}
	return full, nil
}

type recoveryTime struct {
	fromCut, fromRole uint64
}

// Measure the start of the last uninterrupted fully open interval seen
// through the horizon. A later role change can have zero remaining wait.
func (c recoveryCut) follow(d *driver, s *liveNetwork, horizon uint64) (recoveryTime, error) {
	cut, lastRole, opened := s.now, s.now, s.now
	wasFull := false
	for {
		full, err := c.observe(*s)
		if err != nil {
			return recoveryTime{}, fmt.Errorf("tick %d: %w", s.now, err)
		}
		if full && !wasFull {
			opened = s.now
		}
		wasFull = full
		opts := s.choices(horizon)
		if len(opts) == 0 {
			break
		}
		next := opts[0]
		i := next.index
		if next.kind == receive {
			i = s.g.to[i].node
		}
		before := s.nodes[i].roles
		// fire replays the transition and checks the forwarding graph.
		if err := s.fire(d, next); err != nil {
			return recoveryTime{}, fmt.Errorf("%s: %w", next, err)
		}
		if !slices.Equal(before, s.nodes[i].roles) {
			lastRole = s.now
		}
	}
	if !wasFull || s.now > horizon {
		return recoveryTime{}, fmt.Errorf("incomplete restoration at horizon %d", horizon)
	}
	s.now = horizon
	return recoveryTime{opened - cut, max(opened, lastRole) - lastRole}, s.settled()
}

func simulateRecovery(d *driver, r *rand.Rand) (int, recoveryTime, error) {
	// randomLive supplies only the topology. A nil scheduler RNG means
	// reliable unit-latency FIFOs and deterministic simultaneous deliveries.
	s, err := bootLive(d, randomLive(r), nil)
	if err != nil {
		return s.events, recoveryTime{}, err
	}
	if err := s.checkpoint(d, liveInitial); err != nil {
		return s.events, recoveryTime{}, err
	}
	var tree []int
	for e := range s.down {
		if conducts(s, e) {
			tree = append(tree, e)
		}
	}
	c, err := freezeRecovery(s, tree[r.IntN(len(tree))])
	if err != nil {
		return s.events, recoveryTime{}, err
	}
	if err := s.link(d, c.failed, true); err != nil {
		return s.events, recoveryTime{}, err
	}
	wait, err := c.follow(d, &s, liveCut)
	return s.events, wait, err
}

func runRecovery(d *driver, count int, seed uint64) error {
	if count < 0 || count > 0 && uint64(count-1) > math.MaxUint64-seed {
		return fmt.Errorf("invalid random seed range")
	}
	total := 0
	var longest recoveryTime
	for i := range count {
		k := seed + uint64(i)
		events, wait, err := simulateRecovery(d, rand.New(rand.NewPCG(k, 10)))
		if err != nil {
			return fmt.Errorf("replay with -mode recovery -random 1 -seed %d: %w", k, err)
		}
		total += events
		longest.fromCut = max(longest.fromCut, wait.fromCut)
		longest.fromRole = max(longest.fromRole, wait.fromRole)
	}
	if count > 0 {
		fmt.Printf("recovery random cases=%d first_seed=%d events=%d replay=ok\n", count, seed, total)
		fmt.Printf("recovery observed max_cut_to_open_ticks=%d max_role_to_open_ticks=%d horizon=%d\n",
			longest.fromCut, longest.fromRole, liveCut)
	}
	return nil
}
