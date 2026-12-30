// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFaultTrace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "witness.json")
	p := faultPlan{Version: 1, Case: "pair", Until: math.MaxUint64, Checks: []uint64{8, 16}, Faults: []fault{
		{1, "drop", 0, 0}, {7, "delay", 1, 11},
	}}
	if err := writeFaultPlan(path, p); err != nil {
		t.Fatal(err)
	}
	if err := writeFaultPlan(path, faultPlan{}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected overwrite refusal, got %v", err)
	}
	q, err := readFaultPlan(path)
	if err != nil || q.Version != p.Version || q.Case != p.Case || q.Until != p.Until ||
		!slices.Equal(q.Faults, p.Faults) || !slices.Equal(q.Checks, p.Checks) {
		t.Fatalf("round trip %+v: %v", q, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(data, []byte(`"target": 0`)) || bytes.Count(data, []byte(`"ticks"`)) != 1 {
		t.Fatalf("unexpected trace %s: %v", data, err)
	}
	path = filepath.Join(dir, "empty.json")
	p.Checks, p.Faults = nil, nil
	if err := writeFaultPlan(path, p); err != nil {
		t.Fatal(err)
	}
	if q, err := readFaultPlan(path); err != nil || q.Faults == nil || len(q.Faults) != 0 {
		t.Fatalf("empty trace %+v: %v", q, err)
	}
	p.Case = strings.Repeat("x", maxFaultTraceBytes)
	if err := writeFaultPlan(filepath.Join(dir, "oversize.json"), p); err == nil {
		t.Fatal("saved oversize trace")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Fatalf("unexpected files %v: %v", entries, err)
	}
}

func TestFaultTraceInvalid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "input.json")
	read := func(in string) error {
		t.Helper()
		if err := os.WriteFile(path, []byte(in), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := readFaultPlan(path)
		return err
	}
	const prefix = `{"version":1,"case":"pair","until":42,"faults":`
	const valid = prefix + `[]}`
	full := valid + strings.Repeat(" ", maxFaultTraceBytes-len(valid))
	if err := read(full); err != nil {
		t.Fatal(err)
	}
	for i, bad := range []string{
		"", "[]", "null", full + " ", valid + " {}", valid + "X", prefix + "[]",
		strings.Replace(valid, "pair", "\xff", 1),
		`{"case":"pair","until":42,"faults":[]}`,
		`{"version":1,"case":"pair","until":42}`,
		prefix + `null}`, prefix + `[null]}`, prefix + `[],"checks":[null]}`,
		prefix + `[],"case":"triangle"}`, prefix + `[],"Case":"pair"}`,
		prefix + `[],"until":43}`, prefix + `[],"other":0}`,
		prefix + `[{"kind":"drop","at":1}]}`,
		prefix + `[{"kind":"drop","at":1,"target":null}]}`,
		prefix + `[{"kind":"drop","at":1,"target":1,"t\u0061rget":0}]}`,
		prefix + `[{"kind":"drop","at":1,"target":0,"extra":0}]}`,
		prefix + `[{"kind":"drop","at":-1,"target":0}]}`,
		prefix + `[{"kind":"drop","at":18446744073709551616,"target":0}]}`,
		prefix + `[{"kind":"drop","at":1,"target":1.5}]}`,
	} {
		if err := read(bad); err == nil {
			t.Fatalf("accepted malformed trace %d", i)
		}
	}
}

func TestMinimizeFaults(t *testing.T) {
	a, b, c := fault{2, "drop", 0, 0}, fault{3, "delay", 0, 5}, fault{3, "restart", 1, 0}
	p := faultPlan{Version: 1, Case: "pair", Until: 99, Checks: []uint64{10}, Faults: []fault{a, b, c}}
	// Removing c makes a redundant. The final scan must revisit a.
	fails := func(q faultPlan) bool {
		if q.Case != p.Case || q.Version != p.Version || q.Until != p.Until || !slices.Equal(q.Checks, p.Checks) {
			t.Fatalf("changed non-fault inputs %+v", q)
		}
		return slices.Contains(q.Faults, b) && (slices.Contains(q.Faults, a) || !slices.Contains(q.Faults, c))
	}
	got := minimizeFaults(p, fails)
	if !slices.Equal(got.Faults, []fault{b}) {
		t.Fatalf("expected only b, got %+v", got)
	}
	got.Faults[0].Target++
	got.Checks[0]++
	if !slices.Equal(p.Faults, []fault{a, b, c}) || p.Checks[0] != 10 {
		t.Fatal("reduction changed original trace")
	}
	if q := minimizeFaults(p, func(faultPlan) bool { return true }); len(q.Faults) != 0 {
		t.Fatalf("expected empty reproducer, got %+v", q)
	}
	p.Faults = []fault{a, a, b, c, c, c, c, c}
	q := minimizeFaults(p, func(q faultPlan) bool {
		return slices.Contains(q.Faults, c) && slices.Contains(q.Faults, b)
	})
	if !slices.Equal(q.Faults, []fault{b, c}) {
		t.Fatalf("changed order or retained redundant faults %+v", q)
	}
}
