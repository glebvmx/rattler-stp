// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type faultSink struct{ io.Writer }

func (faultSink) Close() error { return nil }

func TestFaultInterrupted(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	p := faultPlan{Version: 1, Case: "pair", Until: 20000, Faults: []fault{{2, "drop", 0, 0}}}
	path := filepath.Join(dir, "input.json")
	if err := writeFaultPlan(path, p); err != nil {
		t.Fatal(err)
	}
	// A repeatable status 1 from the driver on Start hides the bad tail.
	reject := bytes.Repeat([]byte{0, 0, 0, 1, 1}, 32)
	d := &driver{in: faultSink{io.Discard}, out: io.NopCloser(bytes.NewReader(reject))}
	if err := runFaults(d.executeFaults, "", path, "", 0, 0); !errors.Is(err, invalid) {
		t.Fatal(err)
	}
	// A failed checkpoint from the first pass must not escape if replay
	// rejects the plan, loses its driver, or gives a different result.
	for _, problem := range []error{badPlan, io.ErrUnexpectedEOF, nil} {
		calls := 0
		trial := faultTrial(func(faultPlan) (faultResult, error) {
			calls++
			if calls == 1 {
				return faultResult{steps: 17, digest: "first", failure: "checkpoint 1"}, nil
			}
			return faultResult{}, problem
		})
		if _, err := trial.check(p); calls != 2 || err == nil || errors.Is(err, badPlan) || problem == io.ErrUnexpectedEOF && !errors.Is(err, problem) {
			t.Fatalf("second pass %v: calls=%d err=%v", problem, calls, err)
		}
	}
	if paths, err := filepath.Glob(filepath.Join(dir, "rattler-stp-failure-*")); err != nil || len(paths) != 0 {
		t.Fatal("saved incomplete plan", paths, err)
	}
}

func TestFaultReductionInterrupted(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	p := faultPlan{Version: 1, Case: "pair", Until: 20, Faults: []fault{{1, "duplicate", 0, 0}}}
	candidates := 0
	trial := faultTrial(func(q faultPlan) (faultResult, error) {
		if len(q.Faults) == 0 {
			candidates++
			if candidates == 2 {
				return faultResult{}, badPlan
			}
		}
		return faultResult{steps: 5, digest: "stable", failure: "checkpoint 20"}, nil
	})
	_, err := trial.check(p)
	if err == nil || !strings.Contains(err.Error(), "reduction interrupted") || candidates != 2 {
		t.Fatalf("trials=%d err=%v", candidates, err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "rattler-stp-failure-*", "*.json"))
	if err != nil || len(files) != 1 || filepath.Base(files[0]) != "full.json" {
		t.Fatal(files, err)
	}
}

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
	trial := faultTrial(driverTrial)
	t.Run("trailer", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("TMPDIR", dir)
		t.Setenv("STP_UNDER_TEST", os.Getenv("STP_DRIVER"))
		// The isolated bridge through tick 1 issues exactly one Start.
		// Feed just that request to the real driver and append a byte
		// to its response before delivering both in a single short write.
		b := newChange(newTopology(1).initial[0])
		t.Setenv("STP_REQUEST_SIZE", strconv.Itoa(4+len(b.appendTimedState(nil))+13))
		wrapper := filepath.Join(dir, "driver")
		const extra = `#!/bin/sh
set -eu
head -c "$STP_REQUEST_SIZE" | "$STP_UNDER_TEST" >"$TMPDIR/reply"
printf x >>"$TMPDIR/reply"
cat "$TMPDIR/reply"
`
		if err := os.WriteFile(wrapper, []byte(extra), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("STP_DRIVER", wrapper)
		in, out := filepath.Join(dir, "isolated.json"), filepath.Join(dir, "out.json")
		if err := writeFaultPlan(in, faultPlan{Version: 1, Case: "isolated", Until: 1}); err != nil {
			t.Fatal(err)
		}
		err := runFaults(trial, "", in, out, 0, 0)
		if err == nil || !strings.Contains(err.Error(), "trailing driver data") {
			t.Fatal("accepted extra data", err)
		}
		if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("unexpected saved plan", err)
		}
	})
	t.Run("exit", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("TMPDIR", dir)
		t.Setenv("STP_UNDER_TEST", os.Getenv("STP_DRIVER"))
		wrapper := filepath.Join(dir, "driver")
		if err := os.WriteFile(wrapper, []byte("#!/bin/sh\n\"$STP_UNDER_TEST\" || exit $?\nexit 7\n"), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("STP_DRIVER", wrapper)
		path := filepath.Join(dir, "out.json")
		err := runFaults(trial, "mixed", "", path, 0, 0)
		if err == nil || !strings.Contains(err.Error(), "exit status 7") {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("saved before driver exit", err)
		}
		if err := writeFaultPlan(path, faultPlan{Version: 1, Case: "pair", Until: 1}); err != nil {
			t.Fatal(err)
		}
		err = runFaults(trial, "", path, "", 0, 0)
		if err == nil || !strings.Contains(err.Error(), "exit status 7") {
			t.Fatal(err)
		}
		if paths, err := filepath.Glob(filepath.Join(dir, "rattler-stp-failure-*")); err != nil || len(paths) != 0 {
			t.Fatal(paths, err)
		}
	})
	t.Run("trace", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "mixed.json")
		if err := runFaults(trial, "mixed", "", path, 0, 0); err != nil {
			t.Fatal(err)
		}
		if err := runFaults(trial, "", path, "", 0, 0); err != nil {
			t.Fatal(err)
		}
		if err := runFaults(trial, "", "", path, 1, 2); !errors.Is(err, os.ErrExist) {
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
				if err := runFaults(trial, "", path, "", 0, 0); !errors.Is(err, badPlan) {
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
		err := runFaults(trial, "", in, "", 0, 0)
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
			got, err := trial.replay(q)
			if err != nil || !strings.Contains(got.failure, "checkpoint 30001:") {
				t.Fatal("failed to reproduce checkpoint", got, err)
			}
		}
		p.Faults = nil
		if got, err := trial.replay(p); err != nil || got.failure != "" {
			t.Fatal("baseline failed", got, err)
		}
	})
	t.Run("campaign", func(t *testing.T) {
		if err := runFaults(trial, "", "", "", 1000, 1); err != nil {
			t.Fatal(err)
		}
	})
}
