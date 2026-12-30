// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"fmt"
	"math"
	"math/big"
	"slices"
)

// A static label fits in 96 bits. The order is lexicographic, even when
// adopting a better root increases the cost. Port ties do not change it.
type staticLabel struct {
	root uint64
	cost uint32
}

func labelOf(b bridge) staticLabel {
	return staticLabel{b.root, b.cost}
}

func advertised(f bpdu) staticLabel {
	return staticLabel{be.Uint64(f[5:]), be.Uint32(f[13:])}
}

func (a staticLabel) less(b staticLabel) bool {
	return a.root < b.root || a.root == b.root && a.cost < b.cost
}

// Use unbounded arithmetic for the sum, the factor 256 and the queues.
func (s network) potential() *big.Int {
	var total, rank, term big.Int
	for _, b := range s.nodes {
		rank.SetUint64(b.root)
		rank.Lsh(&rank, 32)
		rank.Add(&rank, term.SetUint64(uint64(b.cost)))
		total.Add(&total, &rank)
	}
	total.Lsh(&total, 8)
	for _, q := range s.queues {
		total.Add(&total, term.SetUint64(uint64(len(q))))
	}
	return &total
}

// The sender may have improved since it transmitted the frame. The wire
// label must still be an upper bound on its current label.
func checkAdvertisement(f bpdu, sender bridge, out, weight uint16, ids map[uint64]bool) error {
	a := advertised(f)
	if be.Uint64(f[17:]) != sender.id || be.Uint16(f[25:]) != out {
		return fmt.Errorf("wrong sender on channel from %016x/%04x", sender.id, out)
	}
	if !ids[a.root] || a.root > sender.id || (a.root == sender.id) != (a.cost == 0) || a.less(labelOf(sender)) {
		return fmt.Errorf("impossible advertisement %+v from %016x", a, sender.id)
	}
	if uint64(a.cost)+uint64(weight) > math.MaxUint32 {
		return fmt.Errorf("advertised cost overflows after adding %d", weight)
	}
	return nil
}

// Audit one reachable static snapshot against the fixed point-to-point
// graph. The parent inequalities give a decreasing chain ending at a
// self-root. For the minimum root they also witness a path of cost at
// most the claimed cost. The terminal oracle computes distances separately.
func (g *topology) checkProgress(s network) error {
	if len(s.nodes) != len(g.initial) || len(s.queues) != len(g.to) {
		return fmt.Errorf("static network dimensions changed")
	}
	ids := make(map[uint64]bool, len(s.nodes))
	for i, b := range s.nodes {
		config := g.initial[i]
		if b.id != config.id || ids[b.id] || len(b.ports) != len(config.ports) ||
			len(b.ports) > 255 || len(b.roles) != len(b.ports) {
			return fmt.Errorf("invalid static inventory at node %d", i)
		}
		ids[b.id] = true
		if b.root > b.id || (b.root == b.id) != (b.parent == 0) || (b.parent == 0) != (b.cost == 0) {
			return fmt.Errorf("inconsistent root on %016x", b.id)
		}
		parents := 0
		for j, p := range b.ports {
			c := config.ports[j]
			if p.cost == 0 || p.id == 0 || p.id != c.id || p.cost != c.cost ||
				b.roles[j] > designated || (b.roles[j] == rootPort) != (p.id == b.parent) {
				return fmt.Errorf("invalid port or role on %016x/%04x", b.id, p.id)
			}
			if p.id == b.parent {
				parents++
			}
		}
		if b.parent != 0 && parents != 1 {
			return fmt.Errorf("missing or ambiguous parent port on %016x", b.id)
		}
	}
	for ch, dst := range g.to {
		src := g.to[ch^1]
		u, v := s.nodes[src.node], s.nodes[dst.node]
		out, p := u.ports[src.port].id, v.ports[dst.port]
		fresh := false
		for _, f := range s.queues[ch] {
			if err := checkAdvertisement(f, u, out, p.cost, ids); err != nil {
				return fmt.Errorf("queue %d: %w", ch, err)
			}
			fresh = fresh || advertised(f) == labelOf(u)
		}
		// A strict opportunity to improve must have a current offer in
		// flight. A stale offer in the same FIFO is insufficient.
		if !fresh && (u.root < v.root || u.root == v.root && uint64(u.cost)+uint64(p.cost) < uint64(v.cost)) {
			return fmt.Errorf("channel %d missing current improving advertisement", ch)
		}
		if p.present {
			if err := checkAdvertisement(p.best, u, out, p.cost, ids); err != nil {
				return fmt.Errorf("retained on channel %d: %w", ch, err)
			}
			offer := advertised(p.best)
			offer.cost += uint32(p.cost) // checked above
			if offer.less(labelOf(v)) {
				return fmt.Errorf("unapplied improvement on channel %d", ch)
			}
			if p.id == v.parent && offer == labelOf(v) && labelOf(u).less(labelOf(v)) {
				continue
			}
		}
		if p.id == v.parent {
			return fmt.Errorf("missing descending parent witness on channel %d", ch)
		}
	}
	return nil
}

// The pre-state was checked at boot or after the preceding delivery.
// Its queues and bridge records must be kept intact until this comparison.
func (g *topology) checkDelivery(before, after network, ch int) error {
	if ch < 0 || ch >= len(g.to) || len(before.queues) != len(g.to) ||
		len(before.nodes) != len(g.initial) || len(before.queues[ch]) == 0 {
		return fmt.Errorf("no head to deliver on channel %d", ch)
	}
	if err := g.checkProgress(after); err != nil {
		return err
	}
	x := g.to[ch]
	old, next := before.nodes[x.node], after.nodes[x.node]
	for i, b := range before.nodes {
		a := after.nodes[i]
		if i != x.node && (b.id != a.id || labelOf(b) != labelOf(a) || b.parent != a.parent ||
			!slices.Equal(b.ports, a.ports) || !slices.Equal(b.roles, a.roles)) {
			return fmt.Errorf("delivery on channel %d changed unrelated node %d", ch, i)
		}
	}
	frame := before.queues[ch][0]
	head := advertised(frame)
	w := uint32(old.ports[x.port].cost)
	if head.cost > math.MaxUint32-w || (staticLabel{head.root, head.cost + w}).less(labelOf(next)) {
		return fmt.Errorf("delivery left a cheaper offer on channel %d", ch)
	}
	for j, p := range old.ports {
		// Root, cost, sender and sender port occupy consecutive big-endian fields.
		if j == x.port && (!p.present || bytes.Compare(frame[5:27], p.best[5:27]) < 0) {
			p.best, p.present = frame, true
		}
		if next.ports[j] != p {
			return fmt.Errorf("unexpected retained frame on %016x/%04x", old.id, p.id)
		}
	}
	if labelOf(old).less(labelOf(next)) {
		return fmt.Errorf("increased rank on channel %d", ch)
	}
	improved := labelOf(next).less(labelOf(old))
	sent := 0
	for c, q := range before.queues {
		if c == ch {
			q = q[1:]
		}
		got := after.queues[c]
		// For a strictly better sender, neither a root port nor a
		// superior retained advertisement can suppress this new rank.
		if improved && g.to[c^1].node == x.node && labelOf(next).less(labelOf(after.nodes[g.to[c].node])) && len(got) <= len(q) {
			return fmt.Errorf("missing improving send on channel %d", c)
		}
		if len(got) < len(q) || !slices.Equal(q, got[:len(q)]) {
			return fmt.Errorf("unexpected FIFO mutation on channel %d", c)
		}
		if len(got) > len(q) {
			if !improved || g.to[c^1].node != x.node || len(got)-len(q) != 1 || advertised(got[len(q)]) != labelOf(next) {
				return fmt.Errorf("unexpected send on channel %d", c)
			}
			sent++
		}
	}
	if sent > 255 || after.potential().Cmp(before.potential()) >= 0 {
		return fmt.Errorf("delivery on channel %d failed to decrease potential", ch)
	}
	return nil
}

func (s network) queued() (uint64, error) {
	var n uint64
	for _, q := range s.queues {
		if uint64(len(q)) > math.MaxUint64-n {
			return 0, fmt.Errorf("queue count overflow")
		}
		n += uint64(len(q))
	}
	return n, nil
}

// Feed the same transition to the verified local accounting predicate.
// The independent Go check above computes the entire potential instead.
func (d *driver) auditDelivery(before, after network, v int) error {
	q, err := before.queued()
	if err != nil {
		return err
	}
	r, err := after.queued()
	if err != nil {
		return err
	}
	if q == 0 || r < q-1 || r-(q-1) > 255 {
		return fmt.Errorf("invalid queue delta %d to %d", q, r)
	}
	var data []byte
	for _, b := range []bridge{before.nodes[v], after.nodes[v]} {
		data = be.AppendUint64(data, b.root)
		data = be.AppendUint32(data, b.cost)
	}
	data = be.AppendUint64(data, q)
	data = be.AppendUint64(data, r)
	data = be.AppendUint16(data, uint16(r-(q-1)))
	verdict, err := d.call(bridge{}, event{kind: 7, data: data})
	if err != nil {
		return fmt.Errorf("static delivery accounting: %w", err)
	}
	if len(verdict) != 1 || verdict[0] != 1 {
		return fmt.Errorf("static delivery accounting rejected at node %d", v)
	}
	return nil
}
