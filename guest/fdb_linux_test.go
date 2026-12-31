// SPDX-License-Identifier: Apache-2.0
//go:build linux && amd64

package main

import "testing"

func TestFDBPort(t *testing.T) {
	mac := []byte{2, 0, 0, 0, 1, 3}
	row := make([]byte, 16)
	copy(row, mac)
	row[6], row[12] = 2, 1
	other := make([]byte, 16)
	other[7] = 1
	if p, err := fdbPort(append(other, row...), mac); err != nil || p != 258 {
		t.Fatal(p, err)
	}
	if p, err := fdbPort(other, mac); err != nil || p != 0 {
		t.Fatal(p, err)
	}
	for _, bad := range [][]byte{row[:15], append(row, row...), append(mac, make([]byte, 10)...)} {
		if _, err := fdbPort(bad, mac); err == nil {
			t.Fatal("accepted malformed rows", bad)
		}
	}
	row[7] = 1
	if _, err := fdbPort(row, mac); err == nil {
		t.Fatal("accepted local entry")
	}
}
