// SPDX-License-Identifier: Apache-2.0
package audit

import (
	"encoding/csv"
	"fmt"
	"os"
	"regexp"
	"testing"
)

func TestBaseline(t *testing.T) {
	f, err := os.Open("matrix.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = 14
	rows, err := r.ReadAll()
	if err != nil || len(rows) != 52 {
		t.Fatalf("matrix has %d records including header, error %v", len(rows), err)
	}
	link := regexp.MustCompile(`^https://github\.com/glebvmx/rattler-stp/blob/64946141b619f35dc0aeafa37ad4785aea80ef12/[a-z0-9A-Z_./]+#L[1-9][0-9]*$`)
	profiles := map[string]int{}
	for i, row := range rows[1:] {
		if row[0] != fmt.Sprintf("A%02d", i+1) || (row[3] != "PASS" && row[3] != "PARTIAL") || row[4] == "" {
			t.Fatalf("incomplete property at row %d", i+2)
		}
		profiles[row[5]]++
		for _, j := range []int{7, 9, 11, 13} {
			if row[j-1] == "" || !link.MatchString(row[j]) {
				t.Errorf("%s missing pinned evidence for %s", row[0], rows[0][j-1])
			}
		}
	}
	for _, id := range []string{"RSTP-TIMERS", "RSTP-ROLES", "RSTP-HANDSHAKE"} {
		if profiles[id] == 0 {
			t.Errorf("no coverage for %s", id)
		}
	}
}
