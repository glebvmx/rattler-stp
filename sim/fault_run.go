// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
)

// Persist the original before doing any more driver work. Only a confirmed
// failure with exactly the same diagnostic counts during shrinking.
func saveFailure(d *driver, p faultPlan, failure error) error {
	dir, err := os.MkdirTemp("", "rattler-stp-failure-")
	if err != nil {
		return fmt.Errorf("%w (cannot create witness directory: %v)", failure, err)
	}
	full := filepath.Join(dir, "full.json")
	if err := writeFaultPlan(full, p); err != nil {
		return fmt.Errorf("%w (cannot save witness: %v)", failure, err)
	}
	fmt.Fprintf(os.Stderr, "replay with -mode faults -replay %s\n", full)
	matches := func(q faultPlan) bool {
		_, err := replayFaults(d, q)
		return err != nil && !errors.Is(err, badPlan) && err.Error() == failure.Error()
	}
	if !matches(p) {
		return fmt.Errorf("%w (not reproduced for minimization)", failure)
	}
	small := minimizeFaults(p, matches)
	if !matches(small) {
		return fmt.Errorf("%w (reduced failure not reproducible)", failure)
	}
	path := filepath.Join(dir, "minimal.json")
	if err := writeFaultPlan(path, small); err != nil {
		return fmt.Errorf("%w (cannot save reduced trace: %v)", failure, err)
	}
	return fmt.Errorf("%w (reduced %d to %d faults, replay with -mode faults -replay %s)", failure, len(p.Faults), len(small.Faults), path)
}

func runFaults(d *driver, name, replay, save string, count int, seed uint64) error {
	if name != "" && replay != "" {
		return errors.New("choose either -case or -replay")
	}
	single := name != "" || replay != ""
	if save != "" && !single && count != 1 {
		return errors.New("-save needs -case, -replay or -random 1")
	}
	if count < 0 || count > 0 && uint64(count-1) > math.MaxUint64-seed {
		return errors.New("invalid random seed range")
	}
	runOne := func(label string, p faultPlan) (int, error) {
		result, err := replayFaults(d, p)
		if err != nil {
			if !errors.Is(err, badPlan) {
				err = saveFailure(d, p, err)
			}
			return 0, fmt.Errorf("%s: %w", label, err)
		}
		if save != "" {
			if err := writeFaultPlan(save, p); err != nil {
				return 0, err
			}
		}
		if single || count == 1 || label != "random" {
			fmt.Printf("faults %s graph=%s horizon=%d faults=%d checks=%d steps=%d replay=ok sha256=%s\n",
				label, p.Case, p.Until, len(p.Faults), 1+len(p.Checks), result.steps, result.digest)
		}
		return result.steps, nil
	}
	if replay != "" {
		p, err := readFaultPlan(replay)
		if err != nil {
			return err
		}
		_, err = runOne("replay", p)
		return err
	}
	if name != "" || save == "" {
		for _, c := range faultExamples() {
			if name != "" && c.name != name {
				continue
			}
			if _, err := runOne(c.name, c.plan); err != nil {
				return err
			}
			if name != "" {
				return nil
			}
		}
		if name != "" {
			return fmt.Errorf("unknown fault case %q", name)
		}
	}
	var total uint64
	for i := range count {
		k := seed + uint64(i)
		n, err := runOne("random", randomFaultPlan(k))
		if err != nil {
			return fmt.Errorf("seed %d: %w", k, err)
		}
		if uint64(n) > math.MaxUint64-total {
			return errors.New("step counter overflow")
		}
		total += uint64(n)
	}
	if count != 0 {
		fmt.Printf("faults random cases=%d first_seed=%d steps=%d replay=ok\n", count, seed, total)
	}
	return nil
}
