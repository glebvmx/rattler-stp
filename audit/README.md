# STP and RSTP follow-up audit

The [matrix](matrix.csv) records 51 properties at [6494614](https://github.com/glebvmx/rattler-stp/commit/64946141b619f35dc0aeafa37ad4785aea80ef12), merged into [main](https://github.com/glebvmx/rattler-stp/commit/e754455effd69488baef4ef984c227004bccae9c) with identical contents. Later model changes are outside this snapshot.

Within the recorded scopes, 30 properties passed and 21 have partial coverage. PARTIAL indicates extra restrictions or related behavior still open. A linked lemma can cover a single model step. For example, A42 tests Go arithmetic while the AnTT lemma `bounded` establishes a time bound.

## Three RSTP requirements

See the [profile](https://github.com/glebvmx/network-specs/blob/f6e99fe8e9e08a558b3f3fe3c9501f1ebd4ba1d2/profiles/l2/rstp.md) and [requirements register](https://github.com/glebvmx/network-specs/blob/f6e99fe8e9e08a558b3f3fe3c9501f1ebd4ba1d2/requirements/rstp.json). The profile field also groups supporting checks. Source verification remains **UNVERIFIED** for each ID. Coverage is partial for the other three kinds of evidence.

| ID | Implementation | AnTT result | Go checks and open questions |
| --- | --- | --- | --- |
| RSTP-TIMERS | A38–40, A42, A44–45 | Deadline bound, stale generation exclusion, closure at expiry and mode retention | Before, at and after expiry, refresh and depths 17 and 18. All clocks still need comparison at each step. |
| RSTP-ROLES | A33, A43, A49 | Unique root port with distinct local IDs and a local link between role and port | Reverse order, costs, ties, disabling the winner and low eight bits. General convergence after role changes remains open. |
| RSTP-HANDSHAKE | A34–37, A41, A46–48 | Other ports close during synchronization. Early echo must match the announcement. | Delayed frames, stale reply, lost Agreement, 0x1c, 0x44 and actual 0x0c transmission. Open cases include identical proposals within a generation and multiple attachments to a shared medium. |

The baseline is [IEEE 802.1Q-2022](https://standards.ieee.org/ieee/802.1q/10323/). The catalog entry is available. Clause numbers and normative results await comparison against the official text and [amendments](https://github.com/glebvmx/network-specs/blob/f6e99fe8e9e08a558b3f3fe3c9501f1ebd4ba1d2/ieee/802.1Q.md). Historical 802.1D-1998 references apply only to classic STP.

## Reproduction

1. Use the revision linked from the matrix. Check [portable CI](https://github.com/glebvmx/rattler-stp/actions/runs/53007445337) and the [stand status](https://github.com/glebvmx/rattler-stp/pull/11).
2. Verify the [manifest](https://github.com/glebvmx/rattler-stp/blob/64946141b619f35dc0aeafa37ad4785aea80ef12/ci/proofs.sha256) against SHA-256 `2efb8950288b55b69a5c4cf3b4c74f6d29153e3f0b412afd51ed8e7ce6c09d0f`. The receipt covers the tested commit. The stand passed 51 top-level tests. A test can cover multiple properties.
3. With a verified `STP_DRIVER`, run `go test -count=1 -v ./sim -run '^(TestAudit|TestMixedDriver|TestLiveWire|TestRapidNetworks)$'`. See [verification](../PROOFS.md#verification) for the full suite including Linux.
4. Replay A36 with `go run ./sim -mode rstp -case triangle -replay 3,2,3,0,5,1,1,4,4,4,stall`. The cross-link must remain closed at tick 7680. A37 checks rejection for two attachments and traffic among three single-port bridges.
