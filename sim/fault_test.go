// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFaultBounds(t *testing.T) {
	p := faultPlan{Version: 1, Case: "pair", Until: 1000}
	for i, ops := range [][]fault{
		{{0, "drop", 0, 0}}, {{1, "restart", 2, 0}}, {{1, "delay", -1, 1}},
		{{3, "partition", 1, 12}}, {{1, "repair", 0, 0}}, {{1, "delay", 0, 0}},
		{{1, "delay", 0, math.MaxUint64}}, {{1, "partition", 0, math.MaxUint64}},
		{{1, "drop", 2, 0}}, {{1, "duplicate", 0, 1}}, {{1001, "drop", 0, 0}},
		{{1, "partition", 0, 9}, {9, "partition", 0, 1}}, {{3, "drop", 0, 0}, {1, "drop", 1, 0}},
	} {
		p.Faults = ops
		if _, _, err := compileFaults(p); !errors.Is(err, badPlan) {
			t.Fatalf("accepted plan %d", i)
		}
	}
	p.Faults = []fault{{1, "partition", 0, 9}, {10, "partition", 0, 1}}
	_, ops, err := compileFaults(p)
	if err != nil || len(ops) != 4 || ops[1].Kind != "repair" || ops[2].Kind != "partition" {
		t.Fatal(ops, err)
	}
	p.Checks = []uint64{10, 10}
	if _, _, err := compileFaults(p); !errors.Is(err, badPlan) {
		t.Fatal("duplicate checkpoint")
	}
	if err := runFaults(nil, "", "", "", 2, math.MaxUint64); err == nil {
		t.Fatal("seed overflow")
	}
}

func TestFaultPackets(t *testing.T) {
	head := arrival{1, initialFrame}
	next := arrival{2, tcnFrame}
	for _, kind := range []string{"drop", "duplicate", "delay", "reorder"} {
		s := faultNetwork{timedNetwork: timedNetwork{queues: [][]arrival{{head}}}, held: make([]arrival, 1)}
		a := fault{At: 1, Kind: kind}
		if kind == "delay" {
			a.Ticks = 3
		}
		if err := s.inject(a); err != nil {
			t.Fatal(err)
		}
		s.enqueue(0, next)
		switch kind {
		case "drop":
			if !slices.Equal(s.queues[0], []arrival{next}) {
				t.Fatal(s.queues)
			}
		case "duplicate":
			if !slices.Equal(s.queues[0], []arrival{head, head, next}) {
				t.Fatal(s.queues)
			}
		case "delay":
			if !slices.Equal(s.queues[0], []arrival{{4, initialFrame}, {4, tcnFrame}}) {
				t.Fatal(s.queues)
			}
		case "reorder":
			s.now = 2
			first := s.deliver(0, 1)
			second := s.deliver(0, 1)
			if !slices.Equal(first.data, tcnFrame[:4]) || !slices.Equal(second.data, initialFrame[:]) ||
				first.now != 2 || second.now != 2 || s.held[0].at != 0 || len(s.queues[0]) != 0 {
				t.Fatal("wrong adjacent swap")
			}
		}
	}
}

func TestFaultDriver(t *testing.T) {
	if testing.Short() {
		t.Skip("integration requires STP_DRIVER")
	}
	d, err := openDriver()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.close(); err != nil {
			t.Error(err)
		}
	})
	t.Run("trace", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "mixed.json")
		if err := runFaults(d, "mixed", "", path, 0, 0); err != nil {
			t.Fatal(err)
		}
		if err := runFaults(d, "", path, "", 0, 0); err != nil {
			t.Fatal(err)
		}
		if err := runFaults(d, "", "", path, 1, 2); !errors.Is(err, os.ErrExist) {
			t.Fatal("witness overwritten", err)
		}
	})
	t.Run("invalid", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("TMPDIR", dir)
		for _, ops := range [][]fault{
			{{2, "drop", 0, 0}},    // no arrival at this tick
			{{1, "reorder", 1, 0}}, // the leaf sends no later frame
			{{1, "reorder", 0, 0}, {2, "restart", 0, 0}},
			{{1, "reorder", 0, 0}, {2, "partition", 0, 10}},
		} {
			// At tick 1 forwarding is premature. That failed assertion
			// must not mask an impossible later fault or an unfinished swap.
			for _, checks := range [][]uint64{nil, {1}} {
				p := faultPlan{Version: 1, Case: "pair", Until: 20000, Faults: ops, Checks: checks}
				path := filepath.Join(t.TempDir(), "invalid.json")
				if err := writeFaultPlan(path, p); err != nil {
					t.Fatal(err)
				}
				if err := runFaults(d, "", path, "", 0, 0); !errors.Is(err, badPlan) {
					t.Errorf("checks %v faults %v: %v", checks, ops, err)
				}
			}
		}
		if paths, err := filepath.Glob(filepath.Join(dir, "rattler-stp-failure-*")); err != nil || len(paths) != 0 {
			t.Fatal("saved invalid witness", paths, err)
		}
	})
	t.Run("reduce", func(t *testing.T) {
		// Deliberately ask for an already forwarding tree one tick after
		// cold start. The earlier duplicate and drop are irrelevant.
		dir := t.TempDir()
		t.Setenv("TMPDIR", dir)
		p := faultPlan{Version: 1, Case: "pair", Until: 60000, Checks: []uint64{30001}, Faults: []fault{
			{1, "duplicate", 0, 0}, {1025, "drop", 0, 0}, {30000, "restart", 1, 0},
		}}
		in := filepath.Join(dir, "input.json")
		if err := writeFaultPlan(in, p); err != nil {
			t.Fatal(err)
		}
		err := runFaults(d, "", in, "", 0, 0)
		if err == nil || !strings.Contains(err.Error(), "reduced 3 to 1 faults") {
			t.Fatalf("missing reduction: %v", err)
		}
		dirs, err := filepath.Glob(filepath.Join(dir, "rattler-stp-failure-*"))
		if err != nil || len(dirs) != 1 {
			t.Fatal(dirs, err)
		}
		for file, want := range map[string][]fault{"full.json": p.Faults, "minimal.json": p.Faults[2:]} {
			q, err := readFaultPlan(filepath.Join(dirs[0], file))
			if err != nil || !slices.Equal(q.Faults, want) {
				t.Fatal(q, err)
			}
			_, err = replayFaults(d, q)
			if err == nil || !strings.Contains(err.Error(), "checkpoint 30001:") {
				t.Fatal("failed to reproduce checkpoint", err)
			}
		}
		p.Faults = nil
		if _, err := replayFaults(d, p); err != nil {
			t.Fatal("baseline failed", err)
		}
	})
	t.Run("campaign", func(t *testing.T) {
		if err := runFaults(d, "", "", "", 1000, 1); err != nil {
			t.Fatal(err)
		}
	})
}
