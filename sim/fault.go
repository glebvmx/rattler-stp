// SPDX-License-Identifier: Apache-2.0

package main

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"slices"
)

// A structurally invalid trace or a missed packet is not a counterexample.
var badPlan = errors.New("invalid fault trace")

// Compile bounded interventions independently of bridge outputs. A partition
// includes its repair so deleting that fault never leaves an orphaned link-up.
func compileFaults(p faultPlan) (fixture, []fault, error) {
	var f fixture
	for _, candidate := range examples() {
		if candidate.name == p.Case {
			f = candidate
		}
	}
	if p.Case == "chain" {
		f = fixture{"chain", chainTopology()}
	}
	if f.g == nil || p.Version != 1 || p.Until == 0 || p.Until > 200000 ||
		len(p.Faults) > 64 || len(p.Checks) > 64 {
		return f, nil, fmt.Errorf("%w: unknown fixture, version or out-of-range plan", badPlan)
	}
	var last uint64
	for _, at := range p.Checks {
		if at <= last || at >= p.Until {
			return f, nil, fmt.Errorf("%w: checkpoints must increase inside (0, until)", badPlan)
		}
		last = at
	}
	last = 0
	repairs := make([]uint64, len(f.g.to)/2)
	var ops []fault
	for i, a := range p.Faults {
		if a.At < last || a.At == 0 || a.At > p.Until || a.Ticks > p.Until-a.At ||
			(a.Ticks != 0) != (a.Kind == "delay" || a.Kind == "partition") {
			return f, nil, fmt.Errorf("%w: timing of fault %d", badPlan, i)
		}
		last = a.At
		n := len(f.g.to)
		switch a.Kind {
		case "drop", "duplicate", "delay", "reorder":
		case "restart":
			n = len(f.g.initial)
		case "partition":
			n = len(repairs)
		default:
			return f, nil, fmt.Errorf("%w: unknown kind %q", badPlan, a.Kind)
		}
		if a.Target < 0 || a.Target >= n {
			return f, nil, fmt.Errorf("%w: target of fault %d", badPlan, i)
		}
		if a.Kind == "partition" {
			if a.At < repairs[a.Target] {
				return f, nil, fmt.Errorf("%w: overlapping cuts on link %d", badPlan, a.Target)
			}
			repairs[a.Target] = a.At + a.Ticks
			ops = append(ops, fault{At: repairs[a.Target], Kind: "repair", Target: a.Target})
		}
		ops = append(ops, a)
	}
	// Earlier cuts insert their repairs before new faults at that tick.
	slices.SortStableFunc(ops, func(a, b fault) int { return cmp.Compare(a.At, b.At) })
	return f, ops, nil
}

type faultNetwork struct {
	timedNetwork
	d     *driver
	f     fixture
	down  []bool
	held  []arrival // nonzero tick marks a pending adjacent swap
	steps int
	log   hash.Hash
}

// Identify the replay by an ordered stream of inputs, complete observed
// bridge states, ordered actions and the final snapshot (including queues).
func (s *faultNetwork) step(i int, e event) error {
	tx, err := s.apply(s.d, s.f, i, e)
	if err != nil {
		return err
	}
	s.steps++
	b := []byte{byte(i), e.kind}
	b = be.AppendUint64(b, e.now)
	b = be.AppendUint16(b, e.ingress)
	b = append(b, byte(len(e.data)))
	b = append(b, e.data...)
	b = s.nodes[i].appendObserved(b)
	b = be.AppendUint16(b, uint16(len(tx)))
	for _, a := range tx {
		b = be.AppendUint16(b, a.port)
		b = append(b, a.data[:]...)
	}
	s.log.Write(b)
	return nil
}

func (s *faultNetwork) flush(link int) error {
	for _, ch := range []int{2 * link, 2*link + 1} {
		if s.held[ch].at != 0 {
			return fmt.Errorf("%w: swap on channel %d interrupted at %d", badPlan, ch, s.now)
		}
		s.queues[ch] = nil
	}
	return nil
}

func (s *faultNetwork) inject(a fault) error {
	s.now = a.At
	target := a.Target
	switch a.Kind {
	case "partition", "repair":
		kind := byte(enable)
		if a.Kind == "partition" {
			kind = disable
			if err := s.flush(target); err != nil {
				return err
			}
		}
		s.down[target] = kind == disable
		for _, x := range s.f.g.to[2*target : 2*target+2] {
			id := s.nodes[x.node].ports[x.port].id
			if err := s.step(x.node, event{kind: kind, now: s.now, ingress: id}); err != nil {
				return err
			}
		}
	case "restart":
		// A cold start preserves only the configured ports and physical cuts.
		b := newChange(s.f.g.initial[target])
		for p, ch := range s.f.g.route[target] {
			if err := s.flush(ch / 2); err != nil {
				return err
			}
			if s.down[ch/2] {
				b.gates[p].phase = disabled
			}
		}
		s.nodes[target] = b
		return s.step(target, event{kind: start, now: s.now})
	default:
		q := s.queues[target]
		if len(q) == 0 || q[0].at != a.At || s.held[target].at != 0 {
			return fmt.Errorf("%w: %s needs a free head on channel %d at %d", badPlan, a.Kind, target, a.At)
		}
		switch a.Kind {
		case "drop":
			s.queues[target] = q[1:]
		case "duplicate":
			s.queues[target] = append([]arrival{q[0]}, q...)
		case "delay":
			for i := range q {
				q[i].at = max(q[i].at, a.At+a.Ticks)
			}
		case "reorder":
			s.held[target], s.queues[target] = q[0], q[1:]
		}
	}
	return nil
}

func (s *faultNetwork) fireNext(e scheduled) error {
	s.now = e.at
	if e.kind == advance {
		return s.step(e.index, event{kind: advance, now: e.at})
	}
	x := s.f.g.to[e.index]
	return s.step(x.node, s.deliver(e.index, s.nodes[x.node].ports[x.port].id))
}

func (s *faultNetwork) deliver(ch int, id uint16) event {
	e := s.receiveEvent(ch, id)
	if previous := s.held[ch]; previous.at != 0 {
		previous.at = s.now
		s.queues[ch] = append([]arrival{previous}, s.queues[ch]...)
		s.held[ch] = arrival{}
	}
	return e
}

// Hello frames can be in flight, especially after an off-phase restart.
// Check the instantaneous forwarding forest, not queue emptiness.
func (s *faultNetwork) checkpoint() error {
	if err := checkForest(s.timedNetwork, s.f.g, s.down); err != nil {
		return err
	}
	for _, b := range s.nodes {
		c := b.change
		if c.tc || c.retry != 0 || slices.Contains(c.ack, true) {
			return fmt.Errorf("bridge %016x still processing topology change", b.id)
		}
	}
	return nil
}

type faultResult struct {
	steps   int
	digest  string
	failure string // first failed checkpoint in a completed run
}

func (d *driver) executeFaults(p faultPlan) (faultResult, error) {
	f, ops, err := compileFaults(p)
	if err != nil {
		return faultResult{}, err
	}
	s := faultNetwork{
		timedNetwork: timedNetwork{nodes: make([]timedBridge, len(f.g.initial)), queues: make([][]arrival, len(f.g.to))},
		d:            d, f: f, log: sha256.New(),
		down: make([]bool, len(f.g.to)/2),
		held: make([]arrival, len(f.g.to)),
	}
	for i, b := range f.g.initial {
		s.nodes[i] = newChange(b)
		if err := s.step(i, event{kind: start}); err != nil {
			return faultResult{}, err
		}
	}
	// A failed observation does not change the simulation. Keep executing
	// so a later impossible intervention invalidates the entire candidate.
	var firstFailure string
	for _, limit := range append(slices.Clip(p.Checks), p.Until) {
		for {
			at := limit
			pending := len(ops) > 0 && ops[0].At <= limit
			if pending {
				at = ops[0].At
			}
			opts := s.choices(at)
			// Drain timers first, then apply interventions before deliveries.
			if pending && (len(opts) == 0 || opts[0].at == at && opts[0].kind == receive) {
				if err := s.inject(ops[0]); err != nil {
					return faultResult{}, err
				}
				ops = ops[1:]
			} else if len(opts) > 0 {
				if err := s.fireNext(opts[0]); err != nil {
					return faultResult{}, err
				}
			} else {
				break
			}
		}
		s.now = limit
		if limit == p.Until {
			for ch, old := range s.held {
				if old.at != 0 {
					return faultResult{}, fmt.Errorf("%w: missing second frame on channel %d", badPlan, ch)
				}
			}
		}
		if err := s.checkpoint(); err != nil && firstFailure == "" {
			firstFailure = fmt.Sprintf("checkpoint %d: %v", limit, err)
		}
	}
	s.log.Write([]byte(s.key()))
	return faultResult{s.steps, fmt.Sprintf("%x", s.log.Sum(nil)), firstFailure}, nil
}

// A non-nil error means the run could not validate the entire plan.
type faultTrial func(faultPlan) (faultResult, error)

// Each pass owns its process. Correct response bytes alone cannot establish
// success until the driver has also completed its EOF handling.
func driverTrial(p faultPlan) (faultResult, error) {
	d, err := openDriver()
	if err != nil {
		return faultResult{}, err
	}
	r, err := d.executeFaults(p)
	if exit := d.close(); exit != nil {
		if err != nil {
			return faultResult{}, fmt.Errorf("driver exit: %w (run: %v)", exit, err)
		}
		return faultResult{}, fmt.Errorf("driver exit: %w", exit)
	}
	return r, err
}

func (trial faultTrial) replay(p faultPlan) (faultResult, error) {
	a, first := trial(p)
	if first != nil && !errors.Is(first, badPlan) {
		return faultResult{}, first
	}
	b, second := trial(p)
	if second != nil && !errors.Is(second, badPlan) {
		return faultResult{}, fmt.Errorf("second run: %w", second)
	}
	// Only matching rejections are ordinary invalid reduction candidates.
	// A mismatch here invalidates the reduction itself.
	if first != nil || second != nil {
		if first != nil && second != nil && first.Error() == second.Error() {
			return faultResult{}, first
		}
		return faultResult{}, fmt.Errorf("fault replay diverged: %v vs %v", first, second)
	}
	if a != b {
		return faultResult{}, fmt.Errorf("fault replay diverged: %v vs %v", a, b)
	}
	return a, nil
}
