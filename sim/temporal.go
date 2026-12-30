// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
)

// In FSM mode the small graphs are explored through two Forward Delays.
// Allow extra Hello waves in longer runs for late changes of eligibility.
type timedMode struct {
	name           string
	horizon, until uint64
}

var (
	timers  = timedMode{"timed", searchUntil, runUntil}
	fsm     = timedMode{"fsm", runUntil, 31*helloTicks + 128}
	changes = timedMode{"topology", 35*helloTicks + 128, 117*helloTicks + 128}
)

func (mode timedMode) init(b bridge) timedBridge {
	if mode == changes {
		return newChange(b)
	}
	if mode == fsm {
		return newFSM(b)
	}
	return newTimed(b)
}

func (b timedBridge) appendObserved(buf []byte) []byte {
	buf = b.appendTimedState(buf)
	for _, g := range b.gates {
		buf = append(buf, boolByte(g.learn), boolByte(g.forward))
	}
	if b.change != nil {
		buf = be.AppendUint64(buf, b.change.ageing)
	}
	buf = be.AppendUint64(buf, b.due)
	buf = be.AppendUint64(buf, b.root)
	buf = be.AppendUint32(buf, b.cost)
	buf = be.AppendUint16(buf, b.parent)
	return append(buf, b.roles...)
}

// The topology and silence window are fixed for one search. Keep the global
// clock as well as every local clock, deadline, pending flag and FIFO entry.
func (s timedNetwork) key() string {
	buf := be.AppendUint64(nil, s.now)
	// The script itself is fixed for a fixture.
	buf = be.AppendUint64(buf, uint64(len(s.admin)))
	for _, b := range s.nodes {
		buf = b.appendObserved(buf)
	}
	for _, q := range s.queues {
		buf = be.AppendUint64(buf, uint64(len(q)))
		for _, a := range q {
			buf = be.AppendUint64(buf, a.at)
			buf = append(buf, a.data[:]...)
		}
	}
	return string(buf)
}

func (mode timedMode) witness(f fixture, path []scheduled, err error) error {
	if len(path) == 0 {
		return fmt.Errorf("%w (replay with -mode %s -case %s)", err, mode.name, f.name)
	}
	return fmt.Errorf("%w (replay with -mode %s -case %s -replay %s)", err, mode.name, f.name, traceText(path))
}

// A timed search ends at the horizon. Periodic traffic prevents quiescence.
func (mode timedMode) search(d *driver, f fixture, budget int) (stats, error) {
	var result stats
	if budget < 1 {
		return result, fmt.Errorf("state budget must be positive")
	}
	initial, err := mode.boot(d, f)
	if err != nil {
		return result, err
	}
	type visit struct {
		state timedNetwork
		path  []scheduled
	}
	vertices := []visit{{state: initial}}
	seen := map[string]bool{initial.key(): true}
	result.states = 1
	for i := 0; i < len(vertices); i++ {
		v := vertices[i]
		opts := v.state.choices(mode.horizon)
		if len(opts) == 0 {
			result.terminals++
			if err := mode.checkpoint(v.state, f, mode.horizon); err != nil {
				return result, mode.witness(f, v.path, err)
			}
			// Replay the first (shortest) path to each horizon state from boot.
			end, _, err := mode.simulate(d, f, strings.Split(traceText(v.path), ","), nil, mode.horizon)
			if err != nil {
				return result, mode.witness(f, v.path, err)
			}
			if end.key() != v.state.key() {
				return result, mode.witness(f, v.path, fmt.Errorf("horizon replay diverged"))
			}
		}
		for _, next := range opts {
			result.transitions++
			child := v.state.clone()
			path := append(slices.Clip(v.path), next)
			if _, err := child.fire(d, f, next); err != nil {
				return result, mode.witness(f, path, err)
			}
			key := child.key()
			if seen[key] {
				continue
			}
			if len(vertices) >= budget {
				return result, mode.witness(f, path, fmt.Errorf("incomplete timed search, state budget %d exhausted", budget))
			}
			vertices = append(vertices, visit{child, path})
			seen[key] = true
			result.states++
			result.maxDepth = max(result.maxDepth, len(path))
		}
	}
	if result.terminals == 0 {
		return result, fmt.Errorf("no horizon states")
	}
	return result, nil
}

// With channel zero muted, the last successful Hello is sent at tick
// silenceFrom-helloTicks and received one tick later, with age zero.
const preferredExpiry = silenceFrom - helloTicks + 1 + maxAgeTicks

func (mode timedMode) checkpoint(s timedNetwork, f fixture, at uint64) error {
	if mode == changes && (cut(f) || f.name == "tcn-retry") {
		return checkScenario(s, f, at)
	}
	if !silence(f) || at < preferredExpiry-1 || at >= silenceUntil {
		return s.stable(f.g, mode != timers && at >= mode.horizon)
	}
	x := f.g.to[0]
	b := s.nodes[x.node]
	// The live backup may have a Hello in flight at this exact tick.
	if at == preferredExpiry-1 {
		if b.parent != b.ports[x.port].id || b.timers[x.port].expires != preferredExpiry {
			return fmt.Errorf("preferred port lost early or expiry changed")
		}
		return nil
	}
	if b.ports[x.port].present || b.timers[x.port].expires != 0 {
		return fmt.Errorf("expired information on port %04x", b.ports[x.port].id)
	}
	if f.name == "root-timeout" {
		if b.root != b.id || b.parent != 0 || b.cost != 0 || b.roles[x.port] != designated {
			return fmt.Errorf("isolated bridge did not become root")
		}
	} else {
		alt := f.g.to[2].port
		if b.root != f.g.initial[0].id || b.parent != b.ports[alt].id ||
			b.cost != uint32(b.ports[alt].cost) || b.roles[alt] != rootPort {
			return fmt.Errorf("did not promote the remaining parallel path")
		}
		if mode != timers && (b.gates[alt].phase != listening || b.gates[alt].since != preferredExpiry) {
			return fmt.Errorf("promoted backup did not start its own listening interval")
		}
	}
	return nil
}

// Prefixes identify channels, timers or scripted endpoint events. For deterministic
// fixtures, continue with the lowest eligible channel after the prefix.
func (mode timedMode) simulate(d *driver, f fixture, prefix []string, r *rand.Rand, until uint64) (timedNetwork, []scheduled, error) {
	s, err := mode.boot(d, f)
	if err != nil {
		return s, nil, err
	}
	replay, err := mode.boot(d, f)
	if err != nil {
		return s, nil, err
	}
	if s.key() != replay.key() {
		return s, nil, fmt.Errorf("boot replay diverged")
	}
	var path []scheduled
	droppedAck := false
	limits := []uint64{until}
	if mode == changes && cut(f) {
		limits = []uint64{linkDown - 1, linkUp - 1, until}
	} else if mode == changes && f.name == "tcn-retry" {
		limits = []uint64{retryTick - 1, retryTick, until}
	} else if silence(f) {
		limits = []uint64{searchUntil, preferredExpiry - 1, preferredExpiry, silenceUntil - 1, until}
	} else if until > mode.horizon && (f.name == "pair" || f.name == "parallel" || f.name == "triangle") {
		limits = []uint64{mode.horizon, until}
	}
	for _, limit := range limits {
		for {
			opts := s.choices(limit)
			if len(opts) == 0 {
				break
			}
			n := len(path)
			chosen := opts[0]
			if n < len(prefix) {
				i := slices.IndexFunc(opts, func(e scheduled) bool { return e.String() == prefix[n] })
				if i < 0 {
					return s, path, fmt.Errorf("event %q unavailable at step %d, enabled %v", prefix[n], n, opts)
				}
				chosen = opts[i]
			} else if r != nil && len(opts) > 1 {
				chosen = opts[r.IntN(len(opts))]
			}
			path = append(path, chosen)
			tx, err := s.fire(d, f, chosen)
			if err != nil {
				return s, path, err
			}
			// Compare every changed bridge and ordered action list, including
			// transmissions dropped by the silence scenario.
			actual, err := replay.fire(d, f, chosen)
			if err != nil {
				return s, path, err
			}
			i := chosen.index
			if chosen.kind != advance {
				i = f.g.to[i].node
			}
			if f.name == "tcn-retry" && i == 0 && chosen.at < retryTick {
				for _, a := range tx {
					droppedAck = droppedAck || a.data[4]&128 != 0
				}
			}
			if !slices.Equal(tx, actual) || !slices.Equal(s.nodes[i].appendObserved(nil), replay.nodes[i].appendObserved(nil)) {
				return s, path, fmt.Errorf("replay diverged at %s", chosen)
			}
		}
		if err := mode.checkpoint(s, f, limit); err != nil {
			return s, path, fmt.Errorf("tick %d: %w", limit, err)
		}
	}
	if len(path) < len(prefix) {
		return s, path, fmt.Errorf("trace extends beyond tick %d", until)
	}
	if f.name == "tcn-retry" && !droppedAck {
		return s, path, fmt.Errorf("no acknowledgement to drop")
	}
	if s.key() != replay.key() {
		return s, path, fmt.Errorf("final replay diverged")
	}
	return s, path, nil
}

func (mode timedMode) run(d *driver, name, replay string, budget, count int, seed uint64) error {
	if replay != "" && name == "" {
		return fmt.Errorf("-replay requires -case")
	}
	if count < 0 || (count > 0 && uint64(count-1) > math.MaxUint64-seed) {
		return fmt.Errorf("invalid random seed range")
	}
	fs := timedFixtures()
	if mode == changes {
		fs = append(fs, changeFixtures()...)
	}
	for _, f := range fs {
		if name != "" && f.name != name {
			continue
		}
		if name == "" && (f.name == "pair" || f.name == "parallel" || f.name == "triangle") {
			m, err := mode.search(d, f, budget)
			if err != nil {
				return fmt.Errorf("%s: %w", f.name, err)
			}
			fmt.Printf("%s %s horizon=%d states=%d transitions=%d endpoints=%d max_depth=%d replay=ok\n", mode.name, f.name, mode.horizon, m.states, m.transitions, m.terminals, m.maxDepth)
		}
		var prefix []string
		if replay != "" {
			prefix = strings.Split(replay, ",")
		}
		until := mode.until
		if mode == changes && !cut(f) && f.name != "tcn-retry" {
			until = mode.horizon
		}
		end, path, err := mode.simulate(d, f, prefix, nil, until)
		if err != nil {
			return mode.witness(f, path, err)
		}
		fmt.Printf("%s %s horizon=%d events=%d replay=ok\n", mode.name, f.name, until, len(path))
		if name != "" {
			for _, b := range end.nodes {
				if c := b.change; c != nil {
					fmt.Printf("bridge=%016x root=%016x tc=%t retry=%d ageing=%d entries=%d\n", b.id, b.root, c.tc, c.retry, c.ageing, len(c.entries))
				}
				for i, g := range b.gates {
					fmt.Printf("bridge=%016x port=%04x phase=%s learn=%t forward=%t\n", b.id, b.ports[i].id, phaseName[g.phase], g.learn, g.forward)
				}
			}
			fmt.Printf("trace=%s\n", traceText(path))
			return nil
		}
	}
	if name != "" {
		return fmt.Errorf("unknown %s case %q", mode.name, name)
	}
	return mode.random(d, count, seed)
}

func (mode timedMode) random(d *driver, count int, seed uint64) error {
	total := 0
	for i := range count {
		k := seed + uint64(i)
		r := rand.New(rand.NewPCG(k, 1))
		f := fixture{"random", randomTopology(r)}
		until := mode.until
		if mode == changes {
			until = mode.horizon
		}
		_, path, err := mode.simulate(d, f, nil, r, until)
		if err != nil {
			return fmt.Errorf("replay with -mode %s -random 1 -seed %d: %w", mode.name, k, err)
		}
		total += len(path)
	}
	if count != 0 {
		fmt.Printf("%s random cases=%d first_seed=%d events=%d replay=ok\n", mode.name, count, seed, total)
	}
	return nil
}
