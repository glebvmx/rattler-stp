// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebvmx/rattler-stp/observe"
)

func TestLinuxBridge(t *testing.T) {
	if testing.Short() || os.Getenv("STP_LINUX_GUEST") != "1" {
		t.Skip("requires STP_LINUX_GUEST=1 and the isolated Linux guest")
	}
	d, err := openDriver()
	if err != nil {
		t.Fatal(err)
	}
	complete := false
	t.Cleanup(func() {
		if err := d.close(); err != nil {
			t.Error(err)
		}
		if complete && !t.Failed() {
			fmt.Println("BIDIRECTIONAL_STP_OK")
		}
	})

	const (
		inferior = 0x9000020000000003
		linux    = 0x8000020000000002
		superior = 0x7000020000000001
		p        = 0x8001
	)
	onePort := func(id uint64) bridge {
		return bridge{id: id, ports: []port{{id: p, cost: 4}}}
	}
	step := func(b mixedBridge, e event) (mixedBridge, []mixedAction) {
		t.Helper()
		next, tx, err := d.mixedStep(b, e, 0)
		if err != nil {
			t.Fatalf("bridge %016x event %+v: %v", b.id, e, err)
		}
		return next, tx
	}
	receiveFirst := func(id uint64, config []byte) mixedBridge {
		t.Helper()
		var b mixedBridge
		b.bridge = onePort(id)
		b, _ = step(b, event{kind: start})
		b, _ = step(b, event{receive, 1, p, config})
		if !b.modes[0].classic {
			t.Fatalf("bridge %016x did not migrate on Configuration BPDU %x", id, config)
		}
		return b
	}

	// Migrate both ports without displacing either local root. Only actual
	// Hello transmissions from the driver are delivered to the kernel.
	worse := mixedConfig(onePort(0xa000020000000004))
	var offers strings.Builder
	for _, id := range []uint64{inferior, superior} {
		b := receiveFirst(id, worse[:])
		b, tx := step(b, event{kind: advance, now: helloTicks})
		if b.root != id || len(tx) != 1 || tx[0].port != p || len(tx[0].data) != frameLen ||
			be.Uint32(tx[0].data) != 0 || be.Uint64(tx[0].data[5:]) != id {
			t.Fatalf("expected classic Hello from %016x, got %+v", id, tx)
		}
		fmt.Fprintf(&offers, "%x\n", tx[0].data)
	}
	filename := filepath.Join(t.TempDir(), "offers")
	if err := os.WriteFile(filename, []byte(offers.String()), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "../guest/run.sh", filename)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	fmt.Print(string(out))
	if err != nil {
		t.Fatal(err)
	}
	var records, shadow, classic, pair, flush []string
	for _, line := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(line, "SHADOW "); ok {
			shadow = append(shadow, v)
		}
		if v, ok := strings.CutPrefix(line, "CLASSIC "); ok {
			classic = append(classic, v)
		}
		if v, ok := strings.CutPrefix(line, "PAIR "); ok {
			pair = append(pair, v)
		}
		if v, ok := strings.CutPrefix(line, "FLUSH "); ok {
			flush = append(flush, v)
		}
		if strings.HasPrefix(line, "LINUX_") {
			records = append(records, line)
		}
	}
	if len(records) != 5 || !strings.HasPrefix(records[0], "LINUX_KERNEL=") ||
		!strings.HasPrefix(records[1], "LINUX_BPDU=") ||
		records[2] != "LINUX_ROOT=8000020000000002 port=0 cost=0" ||
		records[3] != "LINUX_ROOT=7000020000000001 port=1 cost=4" || records[4] != "LINUX_STP_OK" {
		t.Fatalf("unexpected Linux guest report %q", records)
	}
	payload, err := hex.DecodeString(strings.TrimPrefix(records[1], "LINUX_BPDU="))
	if err != nil || len(payload) != frameLen || be.Uint32(payload) != 0 ||
		be.Uint64(payload[5:]) != linux || be.Uint64(payload[17:]) != linux {
		t.Fatalf("invalid Linux Configuration BPDU %q", records[1])
	}

	// Start from fresh snapshots so no earlier migration can mask a missed RX.
	child := receiveFirst(inferior, payload)
	if child.root != linux || child.cost != 4 || child.parent != p || child.roles[0] != rootPort {
		t.Fatalf("inferior bridge did not select Linux: %+v", child)
	}
	root := receiveFirst(superior, payload)
	if root.root != superior || root.cost != 0 || root.parent != 0 || root.roles[0] != designated {
		t.Fatalf("superior bridge did not remain root: %+v", root)
	}
	if len(shadow) != 5 || !strings.Contains(shadow[1], " rx ") || !strings.Contains(shadow[2], " root ") || !strings.Contains(shadow[3], " rx ") || !strings.Contains(shadow[4], " root ") {
		t.Fatal(shadow)
	}
	if err := replayShadow(d, strings.NewReader(strings.Join(shadow, "\n")), observe.Log{W: io.Discard}); err != nil {
		t.Fatal(err)
	}
	fmt.Println("SHADOW_STP_OK")
	if len(classic) != 9 || classic[0] != "CLASSIC1 8000020000000002 8001/4" {
		t.Fatal(classic)
	}
	for i, want := range []string{
		" source 020000000101", " sample 1 020000000101 0",
		" source 020000000102", " sample 2 020000000102 1",
		" source 020000000103", " sample 3 020000000103 1",
		" down", " sample 0 020000000103 0",
	} {
		if !strings.HasSuffix(classic[i+1], want) {
			t.Fatalf("observation %d: %q, want suffix %q", i+1, classic[i+1], want)
		}
	}
	if err := replayShadow(d, strings.NewReader(strings.Join(classic, "\n")), observe.Log{W: io.Discard}); err != nil {
		t.Fatal(err)
	}
	fmt.Println("CLASSIC_PORT_FDB_OK")
	// Assert coverage independently of the comparison. A missing frame,
	// missing TC control or truncated post-flush snapshot must fail.
	verify := func(lines []string, want ...string) {
		t.Helper()
		if len(lines) != len(want)+1 {
			t.Fatalf("incomplete capture %q", lines)
		}
		for i, s := range want {
			_, record, ok := strings.Cut(lines[i+1], " ")
			if !ok || record != s {
				t.Fatalf("record %d: %q, want %q", i+1, record, s)
			}
		}
		if err := replayShadow(d, strings.NewReader(strings.Join(lines, "\n")), observe.Log{W: io.Discard}); err != nil {
			t.Fatal(err)
		}
	}
	if len(pair) == 0 || pair[0] != "CLASSIC2 8000020000000002 8001/4 8002/4" {
		t.Fatal(pair)
	}
	verify(pair,
		"frame 8001 020000000201 020000000209 false 0",
		"frame 8001 020000000202 020000000209 false 1",
		"frame 8001 020000000203 020000000204 true 1",
		"frame 8002 020000000204 020000000203 true 2",
		"frame 8001 020000000203 020000000204 true 1",
		"frame 8001 020000000205 020000000203 false 1",
		"fdb 020000000203 1",
		"frame 8002 020000000204 020000000203 true 2",
		"fdb 020000000203 0",
		"fdb 020000000204 2",
		"frame 8001 020000000205 020000000203 true 1",
	)
	fmt.Println("TWO_PORT_AGEING_OK")
	if len(flush) == 0 || flush[0] != "RAPID2 8000020000000002 8001/4 8002/4" {
		t.Fatal(flush)
	}
	upstream := func(flags byte) string {
		return fmt.Sprintf("rx 8001 0 %x", auditFrame(superior, 0, superior, p, 0, flags))
	}
	verify(flush,
		upstream(14),
		fmt.Sprintf("rx 8002 0 %x", auditFrame(superior, 4, linux, 0x8002, 256, 120)),
		"learn 8001 020000000206",
		"learn 8002 020000000207",
		upstream(60),
		"fdb 020000000206 1",
		"fdb 020000000207 2",
		upstream(61),
		"fdb 020000000206 1",
		"fdb 020000000207 0",
		"learn 8002 020000000207",
		"fdb 020000000206 1",
		"fdb 020000000207 2",
	)
	fmt.Println("RSTP_FLUSH_OK")
	complete = true
}
