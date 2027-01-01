<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/qedran-dark.svg">
  <img src="assets/qedran-light.svg" width="360" alt="QEDRAN — Quod Erat Demonstrandum.">
</picture>

# Spanning Tree Protocol

[Qedran](https://github.com/glebvmx/rattler) · **Designed for AI. Verified by mathematics.**

AnTT results apply only to the stated properties and assumptions. Full compiler correctness remains open.

[Русский](README.ru.md) · [Design](DESIGN.md) · [Proofs](PROOFS.md) · [Roadmap](ROADMAP.md)

**v0.11.0** adds an isolated experiment with redundant attachments to a single shared segment and independent Go checks of timed RSTP and migration.

**v0.10.3** keeps silent cold ports from learning or forwarding, adds
a [shared LAN experiment](DESIGN.md#rapid-spanning-tree) and checks flag
and timer boundaries with [independent Go expectations](sim/audit_test.go).

v0.10.0 added [conditional proofs for a single link failure](#one-failed-tree-link).
Classic STP remains the default.

Which of two equal-cost links should a bridge use to reach the root? In the
[parallel-link fixture](sim/network.go), the cables are crossed. The smaller
**sender** port ID wins even though it connects to the larger **local** port ID.
A second fixture delivers the same sender information to two local ports and
forces the final tie-break.

What happens when the preferred link stops delivering BPDUs? The timed
`backup` case keeps the other link alive. At tick 6145 the old information
expires, the receiving bridge switches ports and keeps the same root.
It switches back when the preferred path returns. In `fsm` mode the newly
elected backup starts Listening at tick 6145. The preferred path returns
before the backup can forward any user traffic.

This research library models classic IEEE 802.1D-1998 in
[Qedran](https://github.com/glebvmx/rattler). Both the [static](src/lib.rt)
and [timed](timed/src/lib.rt) APIs take explicit events. A Go simulator
drives the verified executable and compares settled networks with an
independent shortest-path calculation. [AnTT coverage](PROOFS.md) includes
order, election, checked arithmetic, BPDU encoding, timers, local
[port state transitions](gate/src/lib.rt), topology notifications and
[dynamic MAC ageing](fdb/src/lib.rt).

### What converges?

For a fixed lossless network, [AnTT proves a conditional bound](PROOFS.md#conditional-static-convergence)
on successful static deliveries. Under the documented local rules and
shortest-path certificate, the queues drain and every bridge settles on
the minimum root and its shortest path cost. The proof also excludes
cycles of parent pointers in a single snapshot. The static simulator
checks the progress conditions at each delivery using both the Rattler
driver and an independent Go calculation.

**Research use only.** The theorem excludes timers and faults.
General convergence and transient forwarding safety remain open.
The project does not control a switch.

## Run the example

With Go 1.24 or later and a verified driver built as described below, run from
the repository root.

```sh
export STP_DRIVER="$PWD/bazel-bin/driver/driver"
go run ./sim -case parallel
go run ./sim -case triangle -replay 0,2
go run ./sim -random 1000 -seed 1
```

Use the matching v0.11.0 driver for all modes.
The last command explores all reachable FIFO delivery states of three small
fixtures, tests the larger examples and runs 1,000 seeded networks. Use
`-random 1 -seed N` to repeat one random case. An exhausted state budget
returns a failure with a replay prefix.

## One failed tree link

```sh
go run ./sim -mode recovery -random 1000 -seed 1
```

The [new proofs](PROOFS.md#conditional-recovery) separate two questions.
A cut forest with one spare joining the two sides cannot form a forwarding
cycle while only those cables can carry traffic. Connectivity follows
after two Forward Delays **if** the required ports start together, retain
eligible roles and fresh observations, and process the specified gate
steps on time. The clock starts at that reset. The theorem does not bound
the time to elect roles after a fault.

In the sampled rings the longest observed restoration took **7,683 ticks
from the cut** and **7,680 from the last role change**. A tick is 1/256 s.
These measurements apply to the tested schedules.

## Port migration

```sh
go run ./sim -mode migration -random 1000 -seed 1
```

The middle bridge hears a classic root on one port while exchanging rapid
BPDUs with the next bridge on another. Only the classic port waits through
two Forward Delays. The [per-port policy](DESIGN.md#port-migration) also
supports explicit `mcheck`, edge forwarding and latched BPDU Guard.
[Stand results](PROOFS.md#port-migration) include bidirectional Configuration
BPDU tests with a Linux kernel bridge inside a disposable VM. They cover
root selection and a fixed timer profile. Mixed TCN/TCA and production
switch control remain outside this experiment.

## Timed RSTP recovery

```sh
go run ./sim -mode rstp-timed -case root-loss
go run ./sim -mode rstp-timed -case lost-hellos
go run ./sim -mode rstp-timed -case delayed
go run ./sim -mode rstp-timed -random 1 -seed 42
```

The root-loss case disconnects the root of a triangle with frames in
flight. Each component elects a root. After repair the simulator checks
one connected forwarding tree. The delayed case holds initial traffic
past both Forward Delays. Ports stay closed until a peer is heard.
The [timed profile](DESIGN.md#timed-rstp-recovery) adds periodic Hello,
expiry, link generations and TC flush requests. It assumes homogeneous
point-to-point links. [Evidence and limits](PROOFS.md#timed-rstp-recovery).
Limit stable paths to 17 links from the root. The gap between arrivals must
be strictly less than `min(1536, 5120 - Message Age)` ticks. At depth 18
a 512-tick Hello interval already reaches the expiry boundary.

## Rapid Spanning Tree

See how two bridges open their link before the first Forward Delay expires.

```sh
go run ./sim -mode rstp -case pair -replay 1,0,1
go run ./sim -mode rstp -case triangle -replay 3,2,3,0,5,1,1,4,4,4,stall
go run ./sim -mode rstp -case triangle
go run ./sim -mode rstp -random 1000 -seed 1
```

In the pair trace each bridge sends a Proposal. The new Root port replies
with an Agreement. The Designated port checks the echoed priority fields
and starts forwarding. The simulator checks the tree links before advancing
time. It then tests the delayed path for ports without an Agreement.
Named cases print the final roles and a replayable sequence of channel IDs.
End the sequence with `stall` to freeze the remaining queues and advance
each bridge at ticks 3840 and 7680. Use `-replay stall` to withhold all frames.

Use this mode only for a fresh, homogeneous network of reliable point-to-point
links. Switching modes requires a new run. Automatic STP migration, periodic
refresh and failure recovery are outside this [RSTP profile](DESIGN.md#rapid-spanning-tree).
See [what AnTT checks](PROOFS.md#rapid-spanning-tree).

## Run with timers

```sh
go run ./sim -mode timed -case backup
go run ./sim -mode timed -case root-timeout
go run ./sim -mode timed -case pair -replay 1@c1,1@c0,256@t0
go run ./sim -mode timed -random 1000 -seed 1
```

One tick is 1/256 second. A trace entry such as `1@c1` delivers channel 1
at tick 1. `256@t0` advances bridge 0 to a timer deadline. Pass the printed
trace or a prefix to `-replay` with the same case. With no case selected,
the timed search covers three fixtures through tick 1152. Simulations run
through tick 7808. Periodic Hello messages keep the network active.

## Observe port states

```sh
go run ./sim -mode fsm -case triangle
go run ./sim -mode fsm -case backup
go run ./sim -mode fsm -random 1000 -seed 1
```

The named runs print each port's final phase, learning and forwarding
permissions and a replay trace. With the default 15-second Forward Delay,
an eligible port that starts at tick 0 begins learning at tick 3840 and
forwarding at tick 7680. Losing eligibility blocks traffic immediately.
The small-graph search covers tick 7808. Longer runs stop at tick 16000
and check the tree using the actual forwarding permissions.
See [Port state machine](DESIGN.md#port-state-machine) for the event API.

## Break and repair a link

```sh
go run ./sim -mode topology -case link-cut
go run ./sim -mode topology -case root-loss
go run ./sim -mode topology -case tcn-retry
go run ./sim -mode topology -random 1000 -seed 1
```

`link-cut` disconnects the preferred parallel cable. `root-loss` isolates the
old root and checks the new root of the remaining component. Both cases
restore the cable and check the repaired forwarding tree. `tcn-retry`
drops the first acknowledgement and checks retransmission. The trace uses
`18560@d0` for disabling the receiver of channel 0 and `37056@u0` for
enabling it again.

The [topology API](DESIGN.md#topology-changes) also accepts explicit MAC
observations. During a topology change, dynamic entries age after the
active Forward Delay. The ordinary lifetime is 300 seconds.

## Inject faults

What happens if the root loses both of its links and its neighbor
restarts during the split? Run the mixed case, then replay the saved plan.

```sh
go run ./sim -mode faults -case mixed -save mixed.json
go run ./sim -mode faults -replay mixed.json
go run ./sim -mode faults -random 1 -seed 42 -save seed42.json
go run ./sim -mode faults -random 1000 -seed 1
```

The first two commands should print the same step count and SHA-256.
The ring splits at tick 18560. At tick 49280 the oracle checks a tree
in each component. Both links return at tick 51328. At tick 84096
there must be one forwarding tree again.

Try `drop`, `duplicate`, `delay`, `reorder`, `restart` or `partition`
to isolate one effect. The last command runs all seven cases and
1,000 seeded plans. A confirmed checkpoint failure saves the plan and attempts to
remove irrelevant faults. Replay the printed JSON path with `-replay`.
See [fault timing and trace format](DESIGN.md#fault-injection).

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
