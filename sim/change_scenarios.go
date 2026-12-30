// SPDX-License-Identifier: Apache-2.0

package main

import "fmt"

const (
	// Between Hello waves, after the initial Forward Delays and TC window.
	linkDown  = 36*helloTicks + 128
	linkUp    = 72*helloTicks + 192
	retryTick = 2*3840 + helloTicks
)

func cut(f fixture) bool {
	return f.name == "link-cut" || f.name == "root-loss"
}

func chainTopology() *topology {
	chain := newTopology(3)
	chain.connect(0, 1, 2, 3)
	chain.connect(1, 2, 4, 5)
	return chain
}

func changeFixtures() []fixture {
	chain := chainTopology()
	return []fixture{{"link-cut", examples()[1].g}, {"root-loss", chain}, {"tcn-retry", chain}}
}

func checkScenario(s timedNetwork, f fixture, at uint64) error {
	if f.name == "tcn-retry" && at <= retryTick {
		// The middle bridge enters Forwarding with a designated child.
		// Its initial TCN reaches the root, whose first TCA is dropped.
		c := s.nodes[1].change
		if s.nodes[0].change.until != 7681+8960 || !c.tc || !s.nodes[2].change.tc {
			return fmt.Errorf("missing root timer restart or downstream TC propagation")
		}
		if at < retryTick {
			if c.retry != retryTick {
				return fmt.Errorf("expected outstanding TCN through tick %d", retryTick-1)
			}
		} else {
			q := s.queues[1]
			if c.retry != retryTick+helloTicks || len(q) != 1 || q[0] != (arrival{retryTick + 1, tcnFrame}) {
				return fmt.Errorf("missing retransmission on channel 1")
			}
		}
		return nil
	}
	for _, b := range s.nodes {
		if b.change.tc || b.change.retry != 0 {
			return fmt.Errorf("bridge %016x retained TC or an unacknowledged change", b.id)
		}
		for _, ack := range b.change.ack {
			if ack {
				return fmt.Errorf("bridge %016x has a pending TCA", b.id)
			}
		}
	}
	// The original graph is valid before the cut and after repair.
	if !cut(f) || at < linkDown || at >= linkUp {
		return s.stable(f.g, true)
	}
	// The two cut fixtures leave exactly one live cable (channels 2 and 3).
	// Check each component against its known root and forwarding endpoints.
	for ch, x := range f.g.to {
		if len(s.queues[ch]) != 0 {
			return fmt.Errorf("channel %d not drained", ch)
		}
		b := s.nodes[x.node]
		if ch < 2 {
			if b.gates[x.port].phase != disabled || b.roles[x.port] != blocked {
				return fmt.Errorf("channel %d remained active", ch)
			}
			continue
		}
		want := rootPort
		if ch == 3 {
			want = designated
		}
		if b.roles[x.port] != want || !b.gates[x.port].forward {
			return fmt.Errorf("channel %d failed to take over", ch)
		}
	}
	parent := f.g.to[3].node
	child := f.g.to[2]
	for i, b := range s.nodes {
		if i == child.node {
			p := b.ports[child.port]
			if b.root != f.g.initial[parent].id || b.parent != p.id || b.cost != uint32(p.cost) {
				return fmt.Errorf("bridge %016x failed to select surviving path", b.id)
			}
		} else if b.root != b.id || b.parent != 0 || b.cost != 0 {
			return fmt.Errorf("bridge %016x failed to become component root", b.id)
		}
	}
	return nil
}
