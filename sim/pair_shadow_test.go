// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/glebvmx/rattler-stp/observe"
)

func TestPairShadow(t *testing.T) {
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
	run := func(trace string) error { return replayShadow(d, strings.NewReader(trace), observe.Log{W: io.Discard}) }
	const classic = `CLASSIC2 2 8401/4 8402/4
3839 frame 8401 020000000001 020000000002 false 0
3840 frame 8401 020000000001 020000000002 false 1
7680 frame 8401 020000000001 020000000002 true 1
7681 frame 8402 020000000002 020000000001 true 2
7682 frame 8401 020000000003 020000000001 false 1
11519 fdb 020000000001 1
11520 fdb 020000000001 0
11520 fdb 020000000002 2
11520 frame 8401 020000000003 020000000001 true 1
17000 frame 8402 020000000003 020000000001 true 2
93799 fdb 020000000003 2
93800 fdb 020000000003 0`
	// The same-vector control and notification differ only in the TC bit.
	rapid := fmt.Sprintf(`RAPID2 2 8001/4 8002/4
1 rx 8001 0 %x
2 rx 8002 0 %x
3 learn 8001 020000000001
4 learn 8002 020000000002
5 rx 8001 0 %x
6 fdb 020000000001 1
6 fdb 020000000002 2
7 rx 8001 0 %x
8 fdb 020000000001 1
8 fdb 020000000002 0`, auditFrame(1, 0, 1, 0x8001, 0, 14), auditFrame(1, 4, 2, 0x8002, 256, 120), auditFrame(1, 0, 1, 0x8001, 0, 60), auditFrame(1, 0, 1, 0x8001, 0, 61))
	for _, s := range []string{classic, rapid} {
		if err := run(s); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ trace, from, to string }{
		{classic, "false 0", "true 0"},
		{classic, "false 1", "true 1"},
		{classic, "true 2", "false 2"},
		{classic, "020000000001 false 1", "020000000001 true 1"},
		{classic, "11520 fdb 020000000001 0", "11520 fdb 020000000001 1"},
		{classic, "93800 fdb 020000000003 0", "93800 fdb 020000000003 2"},
		{classic, "8402 020000000002", "8403 020000000002"},
		{rapid, "3 learn", "0 learn"},
		{rapid, "020000000002 2", "020000000002 0"},
		{rapid, "000002023d", "000002023c"},
		{rapid, "8 fdb 020000000001 1", "8 fdb 020000000001 0"},
		{rapid, "8 fdb 020000000002 0", "8 fdb 020000000009 0"},
		{rapid, "8 fdb 020000000002 0", "1025 fdb 020000000002 0"},
	} {
		if err := run(strings.Replace(tc.trace, tc.from, tc.to, 1)); err == nil {
			t.Fatalf("accepted %q -> %q", tc.from, tc.to)
		}
	}
}
