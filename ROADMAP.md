# Roadmap

The [static model](src/lib.rt) from v0.1.0 remains the default.
The [timed model](timed/src/lib.rt) in v0.2.0 adds explicit advances,
Hello, Hold, ageing, BPDU refresh, backup promotion and re-election.
The [port state machine](DESIGN.md#port-state-machine) in v0.3.0 adds
Disabled, Blocking, Listening, Learning and Forwarding, gated by the active
Forward Delay. Local administrative events turn ports off and on.
The [topology model](DESIGN.md#topology-changes) in v0.4.0 adds TCN
retransmission, TC and TCA flags, dynamic MAC ageing, and scripted tests
for link repair, root loss and a dropped acknowledgement.
The [fault simulator](DESIGN.md#fault-injection) in v0.5.0 adds scripted
and seeded packet faults, restarts, partition and repair. It checks each
component, saves failing plans and reduces reproducible failures.
The [static convergence theorem](PROOFS.md#conditional-static-convergence)
in v0.6.0 bounds successful deliveries and proves rank stabilization
under explicit graph and trace assumptions. A separate proof rules out
parent-pointer cycles in one snapshot. Full implementation refinement,
transient forwarding safety and convergence with timers or faults remain open.
The [RSTP experiment](DESIGN.md#rapid-spanning-tree) in v0.7.0 adds version 2
frames, explicit roles, synchronization and Proposal/Agreement for a reliable
point-to-point cold start. Classic STP remains a separate tested mode.
The [timed RSTP model](DESIGN.md#timed-rstp-recovery) in v0.8.0 adds periodic
Hello, expiry, fail-closed ports, TC flush requests, link cuts and repair.
The [migration experiment](DESIGN.md#port-migration) in v0.9.0 adds a
classic upstream, per-port mcheck, edge handling and BPDU Guard. The
isolated Linux bridge test covers Configuration BPDU exchange.
The [single-cut proofs](PROOFS.md#conditional-recovery) in v0.10.0 establish
loop freedom under a cut invariant and conditional recovery after two
Forward Delays. Deriving the invariant and stable roles from protocol
traces, general convergence and full mixed-version operation remain open.

The [v0.10.3 audit regressions](PROOFS.md#audit-regressions) cover silent
cold links, a homogeneous shared LAN, learning flags, timer bounds,
retained vectors, port identity across migration and independent Go traces.

## Next milestone

**Rattler NOS.** Design a Go adapter for Linux with explicit clock, receive,
transmit and port-control boundaries. Start with trace replay and a
read-only comparison. Test a separate integration in isolation before
considering authority over forwarding state.

## Integration milestones

1. Track the [51-property baseline](audit/README.md) and separate source review,
   implementation, conditional proof and differential tests for each RSTP ID.
2. Compare the timed model with independent Go transitions on identical
   inputs. Retain the first divergent event and replay delayed handshakes.
3. Extend fault, migration and recovery checks before broadening the supported
   media. Require evidence before relaxing the single-attachment restriction.
4. Replay Linux observations offline, then compare in an isolated guest.
   Keep predicted transmissions, forwarding and FDB actions observational.
5. Require a clean differential run, repeatable fault campaigns and independent
   review before handing the adapter to the Rattler NOS team. Production
   forwarding authority remains a separate decision.

### Integration status

The [shadow runner](DESIGN.md#offline-linux-observation) compares two Linux
elections from an isolated guest. A [classic replay](DESIGN.md#classic-port-and-fdb-observations)
also compares four port-state and FDB snapshots on one veth.
[Two-port replay](DESIGN.md#two-port-forwarding-and-ageing) compares
delivery, filtering and dynamic MAC ageing on a configured guest bridge.
[Rapid replay](DESIGN.md#rstp-flush-observations) compares a selective
TC flush and relearning against the guest fixture. Native Linux RSTP
and exact kernel cleanup timing remain outside these tests.
Arbitrary mixed-version topologies, normative clause review and physical
forwarding authority remain open.
