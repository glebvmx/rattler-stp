// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/glebvmx/rattler-stp/observe"
)

// replayShadow consumes observations only. A predicted frame never becomes
// an input, and no port or FDB operation is sent back to Linux.
func replayShadow(d *driver, in io.Reader, out observe.Predictions) error {
	var b mixedBridge
	var classic *classicShadow
	var rapid rapidTable
	line, steps := 0, 0
	checked := false
	apply := func(e event, epoch uint64) error {
		steps++
		if steps > 100000 {
			return fmt.Errorf("event limit")
		}
		next, tx, err := differentialMixed(d, b, e, epoch)
		if err != nil {
			return err
		}
		b = next
		for i, p := range b.ports {
			g := b.gates[i]
			if err := out.PredictPort(e.now, p.id, b.roles[i], g.phase, g.learn, g.forward); err != nil {
				return err
			}
			if b.clocks[i].flush {
				rapid.flush(p.id)
				if err := out.PredictFlush(e.now, p.id); err != nil {
					return err
				}
			}
		}
		for _, a := range tx {
			if err := out.PredictTX(e.now, a.port, a.data); err != nil {
				return err
			}
		}
		return nil
	}
	record := func(f []string) error {
		if line == 1 {
			if len(f) < 3 || len(f) > 257 {
				return invalid
			}
			id, err := strconv.ParseUint(f[1], 16, 64)
			if err != nil {
				return err
			}
			b.id = id
			for _, s := range f[2:] {
				k, v, ok := strings.Cut(s, "/")
				if !ok {
					return invalid
				}
				p, err := strconv.ParseUint(k, 16, 16)
				if err != nil {
					return err
				}
				cost, err := strconv.ParseUint(v, 10, 16)
				if err != nil {
					return err
				}
				b.ports = append(b.ports, port{id: uint16(p), cost: uint16(cost)})
			}
			switch f[0] {
			case "STP1":
			case "RAPID2":
				if len(b.ports) != 2 {
					return invalid
				}
				rapid = make(rapidTable)
			case "CLASSIC1", "CLASSIC2":
				if (f[0] == "CLASSIC1" && len(b.ports) != 1) || (f[0] == "CLASSIC2" && len(b.ports) != 2) {
					return invalid
				}
				classic = &classicShadow{b: newChange(b.bridge)}
				return classic.apply(d, out, event{kind: start})
			default:
				return invalid
			}
			return apply(event{kind: start}, 0)
		}
		if len(f) < 2 {
			return invalid
		}
		if classic != nil {
			return classic.record(d, out, f)
		}
		t, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil || t < b.now {
			return invalid
		}
		if rapid != nil && (t > 1024 || (f[1] != "rx" && f[1] != "learn" && f[1] != "fdb")) {
			return invalid
		}
		for b.deadline <= t {
			if b.deadline == 0 {
				return invalid
			}
			if err := apply(event{kind: advance, now: b.deadline}, 0); err != nil {
				return err
			}
		}
		switch f[1] {
		case "learn", "fdb":
			if rapid == nil {
				return invalid
			}
			if t > b.now {
				if err := apply(event{kind: advance, now: t}, 0); err != nil {
					return err
				}
			}
			checked = f[1] == "fdb"
			return rapid.record(b, f)
		case "root":
			if len(f) != 5 {
				return invalid
			}
			root, a := strconv.ParseUint(f[2], 16, 64)
			p, c := strconv.ParseUint(f[3], 10, 12)
			cost, x := strconv.ParseUint(f[4], 10, 32)
			if a != nil || c != nil || x != nil {
				return invalid
			}
			if b.now < t {
				if err := apply(event{kind: advance, now: t}, 0); err != nil {
					return err
				}
			}
			if root != b.root || uint16(p) != b.parent&4095 || uint32(cost) != b.cost {
				return fmt.Errorf("tick %d Linux root=%016x port=%d cost=%d, model root=%016x port=%d cost=%d", t, root, p, cost, b.root, b.parent&4095, b.cost)
			}
			checked = true
			return nil
		case "rx", "down", "up":
			checked = false
			if len(f) < 3 {
				return invalid
			}
			id, err := strconv.ParseUint(f[2], 16, 16)
			if err != nil || id == 0 {
				return invalid
			}
			e := event{now: t, ingress: uint16(id)}
			if f[1] == "rx" {
				if len(f) != 5 {
					return invalid
				}
				e.kind = receive
				epoch, err := strconv.ParseUint(f[3], 10, 64)
				if err != nil {
					return err
				}
				e.data, err = hex.DecodeString(f[4])
				if err != nil {
					return err
				}
				if rapid != nil && !validAdvertisement(e.data) {
					return invalid
				}
				return apply(e, epoch)
			}
			if len(f) != 3 {
				return invalid
			}
			e.kind = disable
			if f[1] == "up" {
				e.kind = enable
			}
			return apply(e, 0)
		}
		return invalid
	}
	scanner := bufio.NewScanner(in)
	for scanner.Scan() {
		line++
		if err := record(strings.Fields(scanner.Text())); err != nil {
			return fmt.Errorf("shadow line %d: %w", line, err)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if classic != nil {
		if classic.pending || classic.mac == 0 {
			return fmt.Errorf("classic trace must end with a sample")
		}
		return nil
	}
	if rapid != nil && !checked {
		return fmt.Errorf("rapid trace must end with an FDB check")
	}
	if !checked {
		return fmt.Errorf("trace must end with an election check")
	}
	return nil
}

func runShadow(d *driver, path string) error {
	if path == "" {
		return fmt.Errorf("shadow requires -replay <trace>")
	}
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	return replayShadow(d, in, observe.Log{W: os.Stdout})
}
