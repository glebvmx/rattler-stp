// SPDX-License-Identifier: Apache-2.0

package observe

import (
	"bytes"
	"strings"
	"testing"
)

type ticks uint64

func (t ticks) Ticks() uint64 { return uint64(t) }

type frame []byte

func (f frame) Receive() ([]byte, error) { return f, nil }

func TestRecorder(t *testing.T) {
	for _, n := range []int{35, 36} {
		f := make(frame, 60)
		copy(f, []byte{1, 128, 194, 0, 0, 0})
		f[13] = byte(n + 3)
		copy(f[14:], "BB\x03")
		if n == 36 {
			f[19], f[20] = 2, 2
		}
		f[59] = 255
		b, err := Payload(f)
		if err != nil || !bytes.Equal(b, f[17:17+n]) {
			t.Fatal(b, err)
		}
		var log strings.Builder
		rec := TraceRecorder{ticks(7), &log}
		if err := rec.Capture(f, 0x8001, 2); err != nil {
			t.Fatal(err)
		}
		if err := rec.Election("8000.020000000001", "1", "4"); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(log.String(), "7 root 8000020000000001 1 4\n") || !strings.HasPrefix(log.String(), "7 rx 8001 2 ") {
			t.Fatal(log.String())
		}
		for _, idx := range []int{0, 13, 14, 16, 18, 20} {
			f[idx] ^= 1
			if _, err := Payload(f); err == nil {
				t.Fatalf("accepted mutation at %d", idx)
			}
			f[idx] ^= 1
		}
		for i := 0; i < 17+n; i++ {
			if _, err := Payload(f[:i]); err == nil {
				t.Fatalf("accepted length %d", i)
			}
		}
	}
}
