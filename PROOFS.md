# What the checks establish

There are three different kinds of evidence. The proof checker establishes
theorems for a mathematical domain and checks Rattler contracts. The state
explorer enumerates a finite transition graph. Test results describe the
particular inputs exercised. None of the three establishes complete STP
conformance or general convergence.

## Reference measurements

The [initial implementation](https://github.com/glebvmx/rattler-stp/commit/b626f737494c61781e2eefcc50e23fd94d417835)
produced these results with control A. Its first stand wrapper stopped after
the successful Bazel build because it expected two library-only files from
the driver. The negative controls and Go integration suite ran separately
against the same driver. The corrected wrapper checks all three libraries'
contracts, theorem and typing files, plus the program theorem and verdict
against the [eleven recorded digests](ci/proofs.sha256). Its complete receipt
is required anew on each release commit.

| FIFO fixture | Reachable states | Transitions | Quiescent states | Maximum BFS depth |
|---|---:|---:|---:|---:|
| Pair | 4 | 4 | 1 | 2 |
| Crossed parallel | 28 | 52 | 2 | 5 |
| Triangle | 229 | 605 | 5 | 10 |

All eight quiescent states passed the tree and replay checks. Distinct
histories may retain different neighbor advertisements with the same
observable tree. The ring, diamond, redundant and isolated examples required
29, 12, 21 and 0 deliveries. Seeds 1–1000 exercised 158,592 deliveries before
replay. The three negative fixtures failed at the intended postcondition.

## AnTT contracts and lemmas

| Claim | Domain and source |
|---|---|
| Reflexivity, antisymmetry, transitivity, totality | [Order](election/proofs/Order.antt), for the non-strict relation `Le x y` meaning that y does not strictly outrank x |
| Four-field comparison, final local tie-break | [Order](election/proofs/Order.antt), comparing vectors with equal fifth component gives wire order |
| Membership and minimality | [Selection](election/proofs/Selection.antt), a nonempty list produces a witness, its index and a lower bound against every member |
| Determinism | [Selection](election/proofs/Selection.antt), permutation preserves the selected vector, including repeated values |
| Unique root port | [Selection](election/proofs/Selection.antt), any two minima have equal vectors. Distinct receiving Port IDs make the winning index unique |
| Checked cost | [Order](election/proofs/Order.antt), a representable sum is exact, an excessive sum yields None, adding positive cost strictly increases the path metric |
| BPDU round trip | [roundtrip](codec/proofs/Lib.antt), for every [Valid](codec/specs/Lib.antt) value, decoding the encoded message yields that value |

The [executable comparison, election and cost functions](election/src/lib.rt)
have postconditions in terms of the [model](election/specs/Lib.antt).
The [scan invariant](election/proofs/Invariants.antt) joins the running
minimum to the remaining list. The [bridge contract](src/lib.rt) relates
`winner` to [candidate construction, filtering and the self-root case](specs/Lib.antt).
The [implementation of the codec](codec/src/lib.rt) uses big-endian word
contracts. The reverse direction for arbitrary input bytes is intentionally
absent. A larger payload may carry a suffix and normalization discards it.

Uniqueness assumes one eligible candidate per distinct local identifier. A
root bridge has no root port. The minimum property concerns currently known
information. It says nothing about messages still in flight. The codec domain
bounds every field width, permits only the two defined flag bits, requires a
nonzero port number and Message Age below Max Age.

The application uses total functions in the core. Functional coverage is
limited to the contracts and lemmas above. Event routing, complete action
sequences, I/O fidelity, interpreting the standard, Go and physical switches
remain outside that functional claim. See the [Rattler threat model](https://github.com/glebvmx/rattler/blob/625e6aad8840fc38b11b022cb30f152ca87b94c8/rattle/docs/THREAT_MODEL.md).
Trust includes AnTT's kernel, elaboration and caches, contract interpretation,
source translation into MIR, build rules, the bootstrapped driver and formal
machine models. Resource exhaustion can abort execution. A resource limit or
a timeout gives no proof result.

## Bounded model checking

[Search](sim/search.go) starts all bridges and explores each possible next
nonempty directed FIFO queue in the pair, crossed parallel and triangle
[fixtures](sim/network.go). The state key includes each port record, root,
cost, roles and every ordered queue. Time has no effect in this release.
Reachable terminal states must satisfy the oracle and replay checks. One
predecessor per visited state supplies a shortest replay prefix.

The default limit is 100,000 states per fixture. Exceeding it is an incomplete
check and returns an error. This search does not quantify over other graphs,
message loss, timer values, substitutions of IDs or costs, or arbitrary
topology changes. A search of terminal states cannot rule out transient loops.

## Tests

The Go [test suite](sim/sim_test.go) includes independent BPDU bytes, malformed
headers and lengths, noncanonical input, configuration errors, cost overflow,
the last tie-break and a forced budget exhaustion. The full suite also checks
a ring, diamond, redundant links and a single bridge, then 1,000 reproducible
connected weighted graphs of 2–32 bridges. The initial seed is 1.

For each settled graph the [oracle](sim/oracle.go) checks the minimum bridge
ID, receive-weighted distances, parent ports and exactly one designated
endpoint per link. Connectivity and exactly N−1 active edges establish that
this particular forwarding multigraph is a tree. Replay checks that previously
delivered messages cause no change when reapplied to the final snapshot.

## Verification

Use a clean, independently reviewed checkout on an isolated Linux x86-64 AVX2
host. Provide Bash, Git, Go 1.24 or newer, a C toolchain, coreutils, util-linux,
Bazel 9.3.1 and its populated offline repository cache. Select the Rattle
module under [revision 3237c1496](https://github.com/glebvmx/rattler/tree/3237c1496bb7566637d2bacf51c67d8c984d4e56)
with the [reference compiler and AnTT](ci/toolchain.sha256). The public
source checkout alone does not supply the privately retained control A bytes.
The [recovery procedure](https://github.com/glebvmx/rattler/blob/625e6aad8840fc38b11b022cb30f152ca87b94c8/RECOVERY.md#restore-control-a)
describes their identity and provenance. An independent toolchain build
would be a separate experiment.

```sh
export RATTLE_ROOT=/absolute/path/to/tree/rattle
export BAZEL_ROOT=/absolute/path/to/private-bazel-directory
export EXPECTED_SHA=REPLACE_WITH_REVIEWED_FULL_COMMIT_ID
# Put the repository cache under "$BAZEL_ROOT/repository-cache" first.
bash ci/stand.sh
```

Supply the full reviewed commit ID in place of the placeholder. Use an
exclusive workspace. [The stand script](ci/stand.sh) checks tool identity
and sources, builds the libraries and executable, compares executable bytes
to the verdict and rejects nonempty axiom reports. Each deliberately false
[consumer](tests) must fail at its own postcondition. A parse error, missing
dependency or compiler crash fails the run. Only then does the integration
suite run. The output directory contains a proof digest manifest, logs and a
receipt for that commit. Retain the original outputs. Reuse a matching
receipt after checking the evidence instead of regenerating a released build.

The hosted [workflow](.github/workflows/ci.yml) checks the PR head or main push
and runs the portable Go checks. The separate required commit status
`rattle/stand` attests the isolated run after inspection of its logs, commit
and proof manifest. `Independent review` records a separate review of that
head. A successful portable job alone conveys neither of those results.
An incremental `.dev` run is for diagnostics only. A release also requires
the [external consumer](ci/consumer.sh) to import the exact source archive
by SHA-256 and run a verified client.
