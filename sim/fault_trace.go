// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"unicode/utf8"
)

const maxFaultTraceBytes = 64 << 10

type faultPlan struct {
	Version int      `json:"version"`
	Case    string   `json:"case"`
	Until   uint64   `json:"until"`
	Faults  []fault  `json:"faults"`
	Checks  []uint64 `json:"checks,omitempty"`
}

type fault struct {
	At     uint64 `json:"at"`
	Kind   string `json:"kind"`
	Target int    `json:"target"`
	Ticks  uint64 `json:"ticks,omitempty"`
}

// Decode exact keys once each. Default struct decoding accepts duplicate
// and case-insensitive keys and would turn a missing target into channel 0.
func traceObject(data []byte, fields map[string]any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return fmt.Errorf("expected a JSON object")
	}
	for d.More() {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		key, _ := tok.(string)
		dst, ok := fields[key]
		if !ok {
			return fmt.Errorf("unknown or repeated key %q", key)
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return err
		}
		if string(value) == "null" {
			return fmt.Errorf("null %q", key)
		}
		if err := json.Unmarshal(value, dst); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		delete(fields, key)
	}
	if _, err := d.Token(); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("trailing data after object")
	}
	delete(fields, "checks")
	delete(fields, "ticks")
	if len(fields) != 0 {
		return fmt.Errorf("missing keys %v", slices.Sorted(maps.Keys(fields)))
	}
	return nil
}

func readFaultPlan(path string) (faultPlan, error) {
	f, err := os.Open(path)
	if err != nil {
		return faultPlan{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFaultTraceBytes+1))
	if err != nil {
		return faultPlan{}, err
	}
	if len(data) > maxFaultTraceBytes || !utf8.Valid(data) {
		return faultPlan{}, fmt.Errorf("expected UTF-8 trace of at most %d bytes", maxFaultTraceBytes)
	}
	var p faultPlan
	var events []json.RawMessage
	var checks []*uint64
	if err := traceObject(data, map[string]any{
		"version": &p.Version, "case": &p.Case, "until": &p.Until, "faults": &events, "checks": &checks,
	}); err != nil {
		return faultPlan{}, err
	}
	for i, at := range checks {
		if at == nil {
			return faultPlan{}, fmt.Errorf("null checkpoint %d", i)
		}
		p.Checks = append(p.Checks, *at)
	}
	p.Faults = make([]fault, len(events))
	for i, raw := range events {
		e := &p.Faults[i]
		if err := traceObject(raw, map[string]any{
			"at": &e.At, "kind": &e.Kind, "target": &e.Target, "ticks": &e.Ticks,
		}); err != nil {
			return faultPlan{}, fmt.Errorf("fault %d: %w", i, err)
		}
	}
	return p, nil
}

func writeFaultPlan(path string, p faultPlan) error {
	if p.Faults == nil {
		p.Faults = []fault{}
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if len(data) > maxFaultTraceBytes {
		return fmt.Errorf("trace exceeds %d bytes", maxFaultTraceBytes)
	}
	// Link only a complete file. A previous witness at path must survive.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".trace-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	return os.Link(tmp.Name(), path)
}

// Start from a confirmed failure. Try removing contiguous chunks, ending
// with individual events. A deletion can make an earlier event redundant,
// so restart the scan on success. Neither ticks nor checkpoints move.
func minimizeFaults(p faultPlan, fails func(faultPlan) bool) faultPlan {
	p.Faults = slices.Clone(p.Faults)
	p.Checks = slices.Clone(p.Checks)
	for width := len(p.Faults); width > 0; width /= 2 {
		for i := 0; i < len(p.Faults); {
			j := min(i+width, len(p.Faults))
			trial := p
			trial.Faults = slices.Concat(p.Faults[:i], p.Faults[j:])
			if fails(trial) {
				p, i = trial, 0
			} else {
				i = j
			}
		}
	}
	return p
}
