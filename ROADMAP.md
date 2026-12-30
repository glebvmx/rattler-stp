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
Each further milestone needs its own test scenarios and proof statements.

1. **Convergence proofs.** State fairness and network assumptions, define a
   progress measure, prove stabilization and characterize transient safety.
   Keep bounded searches as regression cases.
2. **RSTP.** Add explicit protocol versions, roles and proposal/agreement.
   Retain classic STP compatibility tests and document migration constraints.
3. **HOP NOS.** Design a Go Linux adapter with explicit clock, receive,
   transmit and port-control boundaries. Start with trace replay and a
   read-only comparison. Test a separate integration in isolation before
   considering authority over forwarding state.
