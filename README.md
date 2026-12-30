# rattler-stp

[Русский](README.ru.md) · [Design](DESIGN.md) · [Proofs](PROOFS.md) · [Roadmap](ROADMAP.md)

Which of two equal-cost links should a bridge use to reach the root? In the
[parallel-link fixture](sim/network.go), the cables are crossed. The smaller
**sender** port ID wins even though it connects to the larger **local** port ID.
A second fixture delivers the same sender information to two local ports and
forces the final tie-break.

This research library implements the static election rules of classic
IEEE 802.1D-1998 in [Rattler](https://github.com/glebvmx/rattler).
AnTT checks contracts for the priority order, selection, arithmetic and
Configuration BPDU codec. A Go simulator drives the Rattler code and compares
settled networks with an independent shortest-path calculation.

**Research use only.** There is no forwarding daemon. Timers, topology changes,
transient loop freedom and a general proof of convergence remain open.

## Run the example

With Go 1.24 or later and a verified driver built as described below, run from
the repository root.

```sh
export STP_DRIVER="$PWD/bazel-bin/driver/driver"
go run ./sim -case parallel
go run ./sim -case triangle -replay 0,2
go run ./sim -random 1000 -seed 1
```

The last command explores all reachable FIFO delivery states of three small
fixtures, tests the larger examples and runs 1,000 seeded networks. Use
`-random 1 -seed N` to repeat one random case. An exhausted state budget
returns a failure with a replay prefix.

## Build and check

The [stand procedure](PROOFS.md#verification) requires the external, pinned
Rattle and AnTT toolchain on Linux x86-64 with AVX2. The release contains
sources, specifications, proofs and tests. The reference toolchain is supplied
separately. A clean Go installation can run the portable tests on its own.

```sh
go test -short ./...
go vet ./...
```

Portable tests cover the oracle and wire plumbing. The full suite requires
`STP_DRIVER` and fails if it is missing. See the [transition API](src/lib.rt),
[priority vectors](election/src/lib.rt) and [BPDU codec](codec/src/lib.rt).

Released under [Apache-2.0](LICENSE). See [NOTICE](NOTICE) for attribution.
