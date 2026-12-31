// SPDX-License-Identifier: Apache-2.0
//go:build extended

package main

import (
	"fmt"
	"testing"
)

// Each worker owns a driver. Only distinct seed intervals run concurrently.
// The stand can bound concurrency with go test -parallel.
func TestExtended(t *testing.T) {
	for first := uint64(1); first <= 10000; first += 1000 {
		t.Run(fmt.Sprintf("seed%d", first), func(t *testing.T) {
			t.Parallel()
			d, err := openDriver()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := d.close(); err != nil {
					t.Error(err)
				}
			})
			const n = 1000
			for _, m := range []timedMode{changes, fsm, timers} {
				if err := m.random(d, n, first); err != nil {
					t.Fatal(err)
				}
			}
			if err := runFaults(d.executeFaults, "", "", "", n, first); err != nil {
				t.Fatal(err)
			}
			if err := runLive(d, "", 100000, n, first); err != nil {
				t.Fatal(err)
			}
			if err := runRecovery(d, n, first); err != nil {
				t.Fatal(err)
			}
			if err := runMixed(d, n, first); err != nil {
				t.Fatal(err)
			}
			if err := runRapid(d, "", "", 100000, n, first); err != nil {
				t.Fatal(err)
			}
			deliveries, err := randomCases(d, n, first)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Printf("static random cases=%d first_seed=%d deliveries=%d replay=ok\n", n, first, deliveries)
		})
	}
}
