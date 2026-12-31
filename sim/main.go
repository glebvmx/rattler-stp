// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func run(d *driver, name, replay string, budget, count int, seed uint64) error {
	if name != "" {
		for _, f := range examples() {
			if f.name != name {
				continue
			}
			var schedule []int
			if replay != "" {
				for _, part := range strings.Split(replay, ",") {
					ch, err := strconv.Atoi(part)
					if err != nil || ch < 0 {
						return fmt.Errorf("invalid channel %q", part)
					}
					schedule = append(schedule, ch)
				}
			}
			n, err := simulate(d, f.g, nil, schedule)
			if err != nil {
				return err
			}
			fmt.Printf("%s deliveries=%d replay=ok\n", name, n)
			return nil
		}
		return fmt.Errorf("unknown case %q", name)
	}
	if replay != "" {
		return fmt.Errorf("-replay requires -case")
	}
	if count < 0 {
		return fmt.Errorf("-random must be nonnegative")
	}
	for _, f := range examples() {
		if f.name == "pair" || f.name == "parallel" || f.name == "triangle" {
			s, err := search(d, f, budget)
			if err != nil {
				return fmt.Errorf("%s: %w", f.name, err)
			}
			fmt.Printf("%s states=%d transitions=%d terminals=%d max_depth=%d replay=ok\n",
				f.name, s.states, s.transitions, s.terminals, s.maxDepth)
		} else {
			n, err := simulate(d, f.g, nil, nil)
			if err != nil {
				return fmt.Errorf("%s: %w", f.name, err)
			}
			fmt.Printf("%s deliveries=%d replay=ok\n", f.name, n)
		}
	}
	n, err := randomCases(d, count, seed)
	if err != nil {
		return err
	}
	if count != 0 {
		fmt.Printf("random cases=%d first_seed=%d deliveries=%d replay=ok\n", count, seed, n)
	}
	return nil
}

func main() {
	mode := flag.String("mode", "static", "static, timed, fsm, topology, faults, rstp, rstp-timed, migration, shadow or recovery")
	name := flag.String("case", "", "pair, parallel, triangle, ring, diamond, redundant, isolated, plus timed root-timeout and backup, topology link-cut, root-loss and tcn-retry, faults drop, duplicate, delay, reorder, restart, partition and mixed, rstp-timed single-link, root-loss, delayed and lost-hellos")
	replay := flag.String("replay", "", "comma-separated channel IDs (optional final stall in rstp), or tick@cN (delivery), tick@tN (timer), tick@dN/tick@uN (link down/up), or trace path in faults or shadow mode")
	save := flag.String("save", "", "write one fault plan to a new JSON file")
	budget := flag.Int("budget", 100000, "maximum number of BFS states per topology")
	count := flag.Int("random", 1000, "number of seeded random graphs or fault plans")
	seed := flag.Uint64("seed", 1, "first random graph or fault seed")
	flag.Parse()
	if *save != "" && *mode != "faults" {
		fmt.Fprintln(os.Stderr, "-save requires -mode faults")
		os.Exit(2)
	}
	var err error
	if *mode == "faults" {
		err = runFaults(driverTrial, *name, *replay, *save, *count, *seed)
	} else {
		var d *driver
		d, err = openDriver()
		if err == nil {
			switch *mode {
			case "shadow":
				if *name != "" {
					err = fmt.Errorf("shadow uses -replay only")
				} else {
					err = runShadow(d, *replay)
				}
			case "recovery":
				if *replay != "" || *name != "" {
					err = fmt.Errorf("recovery uses -random and -seed")
				} else {
					err = runRecovery(d, *count, *seed)
				}
			case "migration":
				if *replay != "" || *name != "" {
					err = fmt.Errorf("migration uses -random and -seed")
				} else {
					err = runMixed(d, *count, *seed)
				}
			case "rstp-timed":
				if *replay != "" {
					err = fmt.Errorf("rstp-timed uses -case or -seed for replay")
				} else {
					err = runLive(d, *name, *budget, *count, *seed)
				}
			case "rstp":
				err = runRapid(d, *name, *replay, *budget, *count, *seed)
			case "static":
				err = run(d, *name, *replay, *budget, *count, *seed)
			case timers.name:
				err = timers.run(d, *name, *replay, *budget, *count, *seed)
			case fsm.name:
				err = fsm.run(d, *name, *replay, *budget, *count, *seed)
			case changes.name:
				err = changes.run(d, *name, *replay, *budget, *count, *seed)
			default:
				err = fmt.Errorf("unknown mode %q", *mode)
			}
			if closeErr := d.close(); err == nil {
				err = closeErr
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
