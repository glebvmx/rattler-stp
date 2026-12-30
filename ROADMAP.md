# Roadmap

The current scope is a static election model. Each milestone extends the
input model and needs its own tests and proof statements.

1. **Timers.** Explicit advances, Hello, Message Age, Max Age and Forward Delay.
   Test exact boundaries, stale information and equal-time event ordering.
2. **Port state machine.** Disabled, blocking, listening, learning and forwarding.
   Specify safety conditions before allowing a forwarding action.
3. **Topology changes.** Link changes, loss of the root, TCN and acknowledgement,
   re-election, and forwarding database ageing.
4. **Fault injection.** Drops, duplicates, delay, reordering, restarts,
   partitions and repair. Save failing traces and minimize them.
5. **Convergence proofs.** State fairness and network assumptions, define a
   progress measure, prove stabilization and characterize transient safety.
   Keep bounded searches as regression cases.
6. **RSTP.** Add explicit protocol versions, roles and proposal/agreement.
   Retain classic STP compatibility tests and document migration constraints.
7. **HOP NOS.** Design a Go Linux adapter with explicit clock, receive,
   transmit and port-control boundaries. Start with trace replay and a
   read-only comparison. Test a separate integration in isolation before
   considering authority over forwarding state.
