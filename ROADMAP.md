# Roadmap

The [static model](src/lib.rt) from v0.1.0 remains the default.
The [timed model](timed/src/lib.rt) in v0.2.0 adds explicit advances,
Hello, Hold, ageing, BPDU refresh, backup promotion and re-election.
It propagates Forward Delay as a parameter. Each further milestone needs
its own test scenarios and proof statements.

1. **v0.3.0 port state machine.** Disabled, blocking, listening, learning and
   forwarding. Use Forward Delay to gate transitions. Specify safety
   conditions before allowing a forwarding action.
2. **Topology changes.** Link changes, loss of the root, TCN and acknowledgement,
   re-election, and forwarding database ageing.
3. **Fault injection.** Generalize the two fixed silence windows to
   drops, duplicates, delay, reordering, restarts,
   partitions and repair. Save failing traces and minimize them.
4. **Convergence proofs.** State fairness and network assumptions, define a
   progress measure, prove stabilization and characterize transient safety.
   Keep bounded searches as regression cases.
5. **RSTP.** Add explicit protocol versions, roles and proposal/agreement.
   Retain classic STP compatibility tests and document migration constraints.
6. **HOP NOS.** Design a Go Linux adapter with explicit clock, receive,
   transmit and port-control boundaries. Start with trace replay and a
   read-only comparison. Test a separate integration in isolation before
   considering authority over forwarding state.
