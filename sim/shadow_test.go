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

func TestClassicShadow(t *testing.T) {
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
	const trace = `CLASSIC1 8000020000000002 8001/4
3839 source 020000000101
3839 sample 1 020000000101 0
3840 source 020000000102
3840 sample 2 020000000102 1
7680 source 020000000103
7681 sample 3 020000000103 1
7682 down
7683 sample 0 020000000103 0
`
	run := func(s string) error { return replayShadow(d, strings.NewReader(s), observe.Log{W: io.Discard}) }
	if err := run(trace); err != nil {
		t.Fatal(err)
	}
	// Classic port priority occupies the high byte. Reusing the RSTP
	// mask here would compare the observed port 1 with 1025.
	priority := strings.Replace(trace, "8001/4", "8401/4", 1)
	if err := run(priority); err != nil {
		t.Fatal(err)
	}
	wrong := strings.Replace(priority, "020000000102 1", "020000000102 1025", 1)
	if err := run(wrong); err == nil || !strings.Contains(err.Error(), "model phase=learning FDB=1") {
		t.Fatalf("wrong classic port number: %v", err)
	}
	for _, tc := range []struct{ from, to, reason string }{
		{"8001/4", "8001/4 8002/4", "shadow line 1"},
		{"3839 sample", "3838 sample", "shadow line 3"},
		{"sample 1", "sample 2", "shadow line 3: tick 3839"},
		{"sample 2", "sample 5", "shadow line 5"},
		{"sample 2 020000000102 1", "sample 2 020000000102 0", "shadow line 5: tick 3840"},
		{"sample 3 020000000103", "sample 3 020000000102", "shadow line 7"},
		{"7682 down", "7682 up", "shadow line 8"},
		{"sample 0 020000000103 0", "sample 0 020000000103 1", "shadow line 9: tick 7683"},
		{"7683 sample 0 020000000103 0\n", "", "classic trace must end"},
	} {
		err := run(strings.Replace(trace, tc.from, tc.to, 1))
		if err == nil || !strings.HasPrefix(err.Error(), tc.reason) {
			t.Fatalf("%s -> %s: %v", tc.from, tc.to, err)
		}
	}
}
