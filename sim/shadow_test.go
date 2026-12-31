// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/glebvmx/rattler-stp/observe"
)

func TestShadow(t *testing.T) {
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
	offer := auditFrame(1, 0, 1, 0x8001, 0, 14)
	const header = "STP1 2 8001/4 8002/7\n"
	prefix := header + fmt.Sprintf("1 rx 8001 0 %x\n1 root 1 1 4\n", offer)
	// A second physical cut during the notification window invalidates
	// every frame from the previously repaired epoch.
	cut := prefix + "2 down 8001\n3 up 8001\n4 down 8001\n5 up 8001\n"
	trace := cut + fmt.Sprintf("6 rx 8001 4 %x\n6 root 1 1 4\n1542 root 2 0 0\n", offer)
	var prior string
	for i := 0; i < 2; i++ {
		var log strings.Builder
		if err := replayShadow(d, strings.NewReader(trace), observe.Log{W: &log}); err != nil {
			t.Fatal(err)
		}
		if i != 0 && log.String() != prior {
			t.Fatal("non-deterministic predictions")
		}
		prior = log.String()
	}
	for _, want := range []string{"1 flush 8002", "1 tx 8001", "6 port 8001 role=1 phase=4", "1542 port 8001 role=2 phase=1"} {
		if !strings.Contains(prior, want) {
			t.Fatalf("missing %s in %s", want, prior)
		}
	}
	for _, tc := range []struct{ input, reason string }{
		{"", "trace must end"},
		{header, "trace must end"},
		{prefix + "2 down 8001", "trace must end"},
		{prefix + "0 root 1 1 4", "shadow line 4: invalid input"},
		{prefix + "1 root 1 2 4", "shadow line 4: tick 1 Linux root="},
		{prefix + "2 rx 8001 0 xx\n3 root 1 1 4", "shadow line 4: encoding/hex:"},
		{cut + fmt.Sprintf("6 rx 8001 2 %x\n7 root 2 0 0", offer), "shadow line 8: invalid input"},
		{header + "1 rx 8001 0 00\n2 root 2 0 0", "shadow line 2: invalid input"},
		{header + "1 start", "shadow line 2: invalid input"},
		{header + "1 root 2 0 0 extra", "shadow line 2: invalid input"},
	} {
		err := replayShadow(d, strings.NewReader(tc.input), observe.Log{W: io.Discard})
		if err == nil || !strings.HasPrefix(err.Error(), tc.reason) {
			t.Fatalf("%q: got %v, want %q", tc.input, err, tc.reason)
		}
	}
}
