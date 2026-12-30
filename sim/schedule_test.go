// SPDX-License-Identifier: Apache-2.0

package main

import (
	"slices"
	"strings"
	"testing"
)

func TestTimedSchedule(t *testing.T) {
	s := timedNetwork{
		nodes:  []timedBridge{{due: 4}, {due: 4}},
		queues: [][]arrival{{{at: 4}, {at: 5}}, {{at: 4}}, {{at: 3}}},
	}
	check := func(until uint64, want ...scheduled) {
		t.Helper()
		if got := s.choices(until); !slices.Equal(got, want) {
			t.Fatalf("through tick %d enabled %v, want %v", until, got, want)
		}
	}
	check(2)
	check(5, scheduled{3, receive, 2})
	s.queues[2] = nil
	check(4, scheduled{4, advance, 0})
	s.nodes[0].due = 8
	check(8, scheduled{4, advance, 1})
	s.nodes[1].due = 0
	check(4, scheduled{4, receive, 0}, scheduled{4, receive, 1})
	key := s.key()
	branch := s.clone()
	branch.nodes[0].due++
	if key == branch.key() || key != s.key() {
		t.Fatal("deadline absent from key or branch changed parent")
	}
	branch = s.clone()
	branch.queues[0] = slices.Clone(branch.queues[0])
	branch.queues[0][1].at++
	if key == branch.key() || key != s.key() {
		t.Fatal("delivery time absent from key or branch changed parent")
	}
}

func TestTimedNetworks(t *testing.T) {
	checkTimedNetworks(t, timers)
}

func TestFSMNetworks(t *testing.T) {
	checkTimedNetworks(t, fsm)
}

func TestChangeNetworks(t *testing.T) {
	checkTimedNetworks(t, changes)
}

func checkTimedNetworks(t *testing.T, mode timedMode) {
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
	pair := examples()[0]
	t.Run("budget", func(t *testing.T) {
		_, err := mode.search(d, pair, 1)
		if err == nil || !strings.Contains(err.Error(), "budget") || !strings.Contains(err.Error(), "-mode "+mode.name+" -case pair -replay 1@c0") {
			t.Fatalf("expected incomplete timed search with witness, got %v", err)
		}
	})
	t.Run("trace", func(t *testing.T) {
		s, path, err := mode.simulate(d, pair, []string{"1@c1", "1@c0", "256@t0"}, nil, mode.until)
		if err != nil {
			t.Fatal(err)
		}
		end, again, err := mode.simulate(d, pair, strings.Split(traceText(path), ","), nil, mode.until)
		if err != nil || !slices.Equal(path, again) || end.key() != s.key() {
			t.Fatalf("saved trace did not replay: %v", err)
		}
		if _, _, err := mode.simulate(d, pair, []string{"2@c0"}, nil, mode.until); err == nil {
			t.Fatal("invalid delivery time accepted")
		}
	})
	t.Run("fixtures", func(t *testing.T) {
		if err := mode.run(d, "", "", 100000, 0, 1); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("random", func(t *testing.T) {
		if err := mode.random(d, 1000, 1); err != nil {
			t.Fatal(err)
		}
	})
}
