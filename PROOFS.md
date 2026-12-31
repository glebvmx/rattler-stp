# What the checks establish

There are three different kinds of evidence. The proof checker establishes
theorems for a mathematical domain and checks Rattler contracts. The state
explorer enumerates a finite transition graph. Test results describe the
particular inputs exercised. None of the three establishes complete STP
conformance or general convergence.

## Reference measurements

The stand uses control A. It checks the contracts, theorem and typing files
of fourteen libraries and the theorem and verdict of the program against
[44 digests](ci/proofs.sha256). The manifest includes the
cold gate predicate and the updated driver for v0.11.0.
The receipt identifies the exact commit tested. Digest counts describe build
artifacts. A single file can contain several theorems.

| FIFO fixture | Reachable states | Transitions | Quiescent states | Maximum BFS depth |
|---|---:|---:|---:|---:|
| Pair | 4 | 4 | 1 | 2 |
| Crossed parallel | 28 | 52 | 2 | 5 |
| Triangle | 229 | 605 | 5 | 10 |

All eight quiescent states passed the tree and replay checks. Distinct
histories may retain different neighbor advertisements with the same
observable tree. The ring, diamond, redundant and isolated examples required
29, 12, 21 and 0 deliveries. Seeds 1–1000 exercised 158,592 deliveries before
replay.

| Timed fixture through tick 1152 | Reachable states | Transitions | Horizon states | Maximum BFS depth |
|---|---:|---:|---:|---:|
| Pair | 12 | 12 | 1 | 10 |
| Crossed parallel | 30 | 49 | 1 | 15 |
| Triangle | 101 | 252 | 1 | 27 |

Each horizon state passed the tree check and replay. The timed simulations
continue through tick 7808. The two scenarios with interrupted delivery
exercise 48 events for `root-timeout` and 63 for `backup`. These counts
exclude the initial Start calls and the second run used for replay. The
1,000 timed networks for seeds 1–1000 produced 796,897 events before replay.

| FSM fixture through tick 7808 | Reachable states | Transitions | Horizon states | Maximum BFS depth |
|---|---:|---:|---:|---:|
| Pair | 53 | 53 | 1 | 51 |
| Crossed parallel | 97 | 129 | 1 | 69 |
| Triangle | 196 | 360 | 1 | 109 |

The three FSM horizon states passed replay and tree checks using actual
forwarding controls. Longer simulations continue through tick 16000.
The 1,000 FSM networks for seeds 1–1000 exercised 1,433,919 events before
replay. The two silence cases took 98 and 129 events respectively.

| Topology fixture through tick 18048 | Reachable states | Transitions | Horizon states | Maximum BFS depth |
|---|---:|---:|---:|---:|
| Pair | 113 | 113 | 1 | 111 |
| Crossed parallel | 197 | 249 | 1 | 149 |
| Triangle | 344 | 532 | 1 | 234 |

Every horizon state passed the forwarding-tree oracle and replay.
The fixed link cut, root loss and lost TCA scenarios ran through tick
60032 and exercised 463, 600 and 606 events respectively.
The 1,000 topology networks for seeds 1–1000 exercised 1,739,164
events through tick 18048 before replay.

### Fault injection tests

The [Go fault scheduler](sim/fault.go) uses the topology transition from
v0.4.0. Fault campaigns are simulation tests. AnTT does not cover the scheduler, restart policy,
component oracle or reduction algorithm. The finite searches above keep
their original delivery assumptions.

Seven [named cases](sim/fault_cases.go) exercise single faults and a mixed
ring split. Seeds 1–1000 exercise 1,159,015 successful bridge steps before
replay, including starts and administrative events. Each seed uses one of
seven fixed graphs, a packet fault at boot, further faults on root traffic,
a random cut set and a restart during the cut. Each run checks the
[forwarding forest](sim/fault_oracle.go) while split and the restored tree
later. The checks apply at the specified ticks. They give no bound on
recovery in general and allow transient loops between observations.

The [reduction test](sim/fault_test.go) deliberately asks for forwarding
one tick after restart. It checks that both saved traces reproduce the
same failed checkpoint, that three faults reduce to the single restart
and that the undisturbed run succeeds. A prematurely chosen observation
can fail even with correct protocol behavior.

## Conditional recovery

### Machine-checked properties

[Cut.antt](recovery/proofs/Cut.antt) uses physical cable IDs and finite
walks. A cycle is a nonempty closed walk without repeated cable IDs.
A cable conducts only if present with both ends forwarding.

* Assume a base forest, a labelling constant along each base edge and
  a single spare whose endpoints have different labels. Every conducting
  cable must belong to the base or equal that spare. Then `safe` proves
  acyclicity for any such snapshot. A walk with distinct cables either
  stays in the forest or crosses the cut exactly once and ends on the
  other side. The `parallel` corollary also excludes a two-cable loop.
* Assume each member can reach a spare endpoint by base cables. With
  the base and spare conducting, `connected` constructs walks between
  every pair of members by reversing and joining finite paths. This
  connectivity result can be used independently of the timing argument.

[Window.antt](recovery/proofs/Window.antt) reasons about the `drive`
specification checked against [the timed implementation](rstime/src/lib.rt).
The local lemmas exclude forwarding for losing roles and for non-root
ports on synchronization. In the fast case, assuming an actual selected
Proposal and matching echo within one delivery bound each, the two local
gates can open within twice that bound. The lemma uses a waiting
Designated gate and a live observation at both calls.

For the delay path, let every required endpoint start with a reset at
the same tick s and retain a fixed Root or Designated role. Assume the
end tick is representable, the gates stay enabled, every call has an
unexpired observation, and no further reset, synchronization or echo
intervenes. A trace supplies the actual successful gate equations at s,
s + 3840 and s + 7680, with arbitrary finite lists of live steps in
between. Each call has its own expiry. One lifetime cannot span a full
Forward Delay. Induction shows intervening calls preserve the running
phase and deadline. `finish` derives forwarding at s + 7680.
`after-window` combines two trace witnesses on every base cable and the
spare with physical presence and the base paths to derive connectivity.
The witnesses describe inputs and transition equations, without assuming
the final gates forward.

These are conditional statements. The proof does not derive the cut
invariant, timely delivery, stable roles or a common reset from arbitrary
executions of the network. It does not verify the Go adapter, migration,
the scheduler, or convergence after unrestricted failures.

### Observations from tests

The driver tests cover the cable truth table, deadline overflow, malformed
inputs and actual gate transitions through two waits with periodic refresh.
PCG(seed, 10) seeds 1–1000 exercise rings of two to five bridges with
reliable unit-latency FIFO links. A cut at tick 11904 lasts through tick
25728. The [simulator](sim/recovery_network.go) checks the cut assumptions,
the active forest and the final independent oracle over **511,522 events**
before replay. The maximum measured time to sustained connectivity through
the horizon was 7683 ticks from the cut and 7680 from the last role change.
The theorem starts at a qualifying reset. These sampled maxima describe
different intervals. There is no new exhaustive exploration in this mode.

## Port migration

**AnTT.** The [policy lemmas](migration/proofs/Safety.antt) check the
guard latch, classic selection, hold boundary and explicit probe on
functions called by [the implementation](migration/src/lib.rt). The step
contract checks monotone time and rollback on error. These local results
do not prove the composition with the timed protocol, correct processing
of every packet, Linux behaviour or mixed-network convergence.

**Tests.** PCG(seed, 9), seeds 1–1000, produces 99,000 events before
replay. The [chain](sim/migration_network.go) has a scripted classic
source and two running Rattler bridges. Checks include per-port isolation,
both delay boundaries, root cost, the forwarding tree and replay.
Separate driver tests exercise guard, reset, mcheck, malformed frames and
overflow. There is no new exhaustive state search for this mode.

**Linux guest.** [TestLinuxBridge](sim/migration_linux_test.go) passes two
actual driver transmissions into a NIC-less QEMU guest. A Linux
6.12.122+deb13-amd64 bridge retained its local root on inferior information,
then selected the superior root on port 1 with cost 4. The driver processed
a captured kernel Configuration BPDU in both priority orders. This is a
bidirectional payload and election test using local veth interfaces.
It exercises neither an external switch nor Linux RSTP.

The full stand additionally needs an x86-64 Linux kernel, its matching
bridge and veth modules, QEMU with TCG, iproute2, kmod, cpio, gzip, xz
and zstd. See [the guest launcher](guest/run.sh) for paths. Set `QEMU`
to the executable, `KVER` and `KERNEL` to select an installed kernel
and `QEMU_BIOS` if needed. No host interface or privileged host setup is
required. The stand requires both guest and reverse-direction receipts.

## Timed RSTP recovery

**AnTT.** The [local lemmas](rstime/proofs/Safety.antt) bound every successful
expiry by both three Hellos and the remaining Max Age. A different generation
fails freshness. A disabled or expired gate cannot forward, even with a
matching echo. Contracts connect expiry, freshness and gate control to
[executable functions](rstime/src/lib.rt). The public step checks clock
monotonicity and unchanged state on error. These claims do not establish
network convergence, correct scheduling, global TC propagation or absence
of transient loops.

**Bounded exploration.** The [pair search](sim/rstime_network.go) reaches
17 states over 19 transitions through tick 1152, one horizon state and
maximum depth 13. Links are fixed with unit latency. Timers take priority
in bridge order and all simultaneous FIFO delivery choices are explored.
The key includes clocks, port generations and queued bytes. The horizon
does not imply quiescence.

**Tests.** Seven fixed topologies, a triangle with delivery held through
tick 7681, one-way Hello loss, one cable cut and isolation of the root
exercise explicit clocks. PCG(seed, 8) seeds 1–1000 cover rings of two
to five bridges with one startup drop, FIFO jitter, random delivery ties,
a cut at tick 12288 and repair at 25728. The reference run processes
829,494 events before counting replays. Each transition is repeated from
the same input. The simulator checks for a forwarding cycle at every step
and compares the forest at checkpoints with the component oracle, including
tick 41088 after repair. This sample excludes arbitrary reordering and
persistent loss.
Regressions cover a second cut late in the TC window, a stable depth-17
chain and the loss of forwarding at the depth-18 expiry boundary.

## Audit regressions

[TestAudit](sim/audit_test.go) compares the driver to independent Go
expectations for a single-port timed trace, refresh at expiry, port
selection in both arrival orders, a near-limit clock and shared gates.
The timed trace compares each transition, transmitted bytes and clocks.
The silent-link test withholds every initial frame across three deadlines
and checks recovery after delivery. The `silent-timeout` lemma proves
the local deferral predicate when the wait expires without an observation
or matching echo. A second test pauses a partially synchronized
triangle for two deadlines and checks recovery after draining the queues.
The shared LAN test delivers each bridge's Designated information to both
peers and checks the two delay intervals. A second attachment to that
segment must be rejected at Start.

The migration tests reject duplicate classic port numbers and check a
late Agreement after the Learning advertisement. The wire tests mutate
retained and emitted flags separately. Replay checks determinism.
These independent traces cover selected inputs, not every transition
of a second protocol implementation.

## Rapid Spanning Tree

### Machine-checked properties

The [RST BPDU round trip](rstbpdu/proofs/Lib.antt) proves that decoding
the encoding returns the original fields. The [domain](rstbpdu/specs/Lib.antt)
requires the stated field widths, a nonzero 12-bit port number and Message
Age below Max Age. All flag octets are covered. The [handshake profile](DESIGN.md#rapid-spanning-tree)
accepts a smaller subset when using these frames as events.

The [AnTT lemmas](rapid/proofs/Safety.antt) refer to the [specifications](rapid/specs/Lib.antt)
in the contracts of the [Rattler port functions](rapid/src/lib.rt).

* A Root role requires the selected local port ID. During synchronization
  a Root transition forwards. A successful transition at any different
  port ID disables both learning and forwarding. Alternate and Backup
  discard regardless of a match.
* For a Designated port to enter Forwarding from a closed gate without
  a match, it must finish its Learning interval. For an earlier opening
  with an input frame outside synchronization, `early-echo` requires
  the correct ingress, flag byte 120 or 68 and equal priority fields.
  `echo` identifies those four fields individually.
* The `step` postconditions preserve monotone time and the original state
  on error. The classic winner scan and checked cost addition are reused.

The synchronization result concerns the local transition given its role
and synchronization inputs. The proof does not establish that a full
execution selects those inputs, sends all required frames or reaches a
loop-free tree. In particular the static delivery argument below cannot
be transferred to repeated proposals and agreements.

### Bounded state exploration

For each fixture the [Go search](sim/rapid_network.go) starts all bridges,
then chooses any pending FIFO head at tick zero. Keys contain bridge
records, roles, gates, controls, and complete ordered frames. Counts cover
only that delivery graph. A separate probe copies each of the 637 states
with pending deliveries, freezes the queues and checks the forwarding graph
after advancing each bridge at ticks 3840 and 7680. A failure prints a
replay sequence ending in `stall` to preserve that pause. Exhausting the state budget is an error.

| RSTP fixture | States | Transitions | Drained states | Maximum BFS depth |
|---|---:|---:|---:|---:|
| Pair | 5 | 5 | 1 | 3 |
| Crossed parallel | 46 | 88 | 2 | 7 |
| Triangle | 594 | 1658 | 5 | 15 |

Every explored step checks the forwarding graph for cycles, counting a
link only when both ends forward. Each drained state must agree with the
independent shortest-path oracle. Both ends of every tree edge must already
forward. The simulator then advances all bridges in a fixed order at 3840 and
7680 and checks the final tree and remaining delayed ports. These checks
exclude arbitrary timer interleavings, losses, restarts and mixed versions.

### Tests and replay

The [driver tests](sim/rapid_driver_test.go) compare 1,024 generated payloads
with the Rattler codec, covering all flag octets. They exercise invalid
headers and lengths, classic isolation, repeated synchronization, mismatched
echoes, ties, Backup, fallback, deadline ordering and overflow. The
[network tests](sim/rapid_network_test.go) repeat each transition with
the same input and compare snapshots and ordered transmissions. Seeds
1–1000 with PCG(seed, 7) exercised 225,142 deliveries before replay.

## Conditional static convergence

The [AnTT theorem `converges`](convergence/proofs/Network.antt) quantifies
over a trace of natural-number labels and queue counts. For any vertex
with the graph certificate below, every observation at or beyond the
delivery bound has empty queues and the certified rank. The same bound
works for all vertices. The proof has no bound on the number of vertices,
path length or order of deliveries. Its premises describe the static
protocol at the level of successful deliveries. The correspondence of
the full implementation to those premises is tested.

### How to instantiate the theorem

Use a finite, connected, fixed graph of point-to-point cables between
distinct bridges. IDs are unique. Each direction has the positive cost
of its receiving port. Parallel cables are allowed. Use at most 255 ports
per bridge, one cold start per bridge, and reliable, unmodified messages.
All attempted path sums must fit in 32 bits, including stale and losing
offers. There are no timers, faults, restarts or external advertisements.

Let `l(t,v) = root × 2³² + cost`. Here `t` counts completed deliveries.
The [rank and potential](convergence/specs/Lib.antt) are mathematical
naturals. Lower rank wins. A better root can outweigh any representable
cost increase. The [unique-fields lemma](convergence/proofs/Paths.antt)
recovers both fields from rank equality when both costs fit.

1. **Delivery and stopping.** Start with one announcement per directed
   cable. Whenever work remains, take one frame, change only the receiver
   and append its transmissions. A scheduler may choose any nonempty FIFO.
   It must keep taking steps while work exists. Idle time is omitted.
   An empty network stays empty and the execution is padded with unchanged
   snapshots. The proof bounds successful deliveries, with no bound on
   elapsed time or failed attempts.
2. **Local accounting.** Let `M` be the sum of ranks and `Q` the total
   number of queued frames. The [Delivery predicate](convergence/proofs/Progress.antt)
   decomposes adjacent sums into the same remainder and the receiving
   bridge's old and new ranks. The [Rattler guard](convergence/src/lib.rt)
   checks a non-increasing rank, at most 255 sends, and
   `Q' + 1 = Q + sent`. A send requires a strict improvement.
   A tie on root and cost permits a port change without a send.
3. **Origins.** Ranks never increase. A changed rank at v must be at
   least the preceding rank of some sender u plus its edge cost w.
   This permits delayed offers from a sender that has since improved.
4. **Cables.** For each edge u → v, `p(t,a)` counts frames of rank a
   in that direction. Counts are bounded by Q. A newly improved u with
   strictly smaller rank than v announces its new rank on this edge.
   When the last copy of a rank a leaves this queue, the resulting
   rank at v is at most a + w. These are local send and receive rules.
   Empty queues and eventual receipt of the optimum are conclusions.

### From progress to the shortest path

The [progress proof](convergence/proofs/Progress.antt) uses
`Φ = 256 × M + Q`. Without improvement the queue shrinks by one.
With improvement M drops by at least one and Q grows by at most 254.
Thus every delivery strictly decreases Φ. The `remaining` lemma proves
`Φ(t) + t ≤ Φ(0)` while work remains. At every `t ≥ Φ(0)` the queues
are empty. The `stable` lemma shows that any observation unchanged on
empty-queue steps is then constant. This conservative bound is generally
far larger than the test budget.

By induction, `covered` shows that a strictly improving edge
`l(t,u) + w < l(t,v)` still has the sender's current rank in flight.
A better sender announces again. For an unchanged sender the last copy
could only disappear by relaxing the receiver. Thus after draining,
`l(v) ≤ l(u) + w` on every edge. The [walk proof](convergence/proofs/Paths.antt)
sums these inequalities along an arbitrary finite path.

Independently choose a graph function D below the initial labels, with
`D(v) ≤ D(u) + w` on every edge. The `lower` lemma preserves this
bound by induction using Origins. Supply a path from the initial root
candidate r to the target whose total cost C satisfies
`D(target) = rank(r,C)`. The walk gives the matching upper bound at
rest. One standard certificate takes the minimum bridge ID for r,
shortest distances for the costs of D and a shortest path to each
vertex. The graph certificate talks only about the graph and boot
labels. Constructing those paths and distances for arbitrary graphs
is outside AnTT coverage. The simulator uses a separate Dijkstra oracle.

### Safety and proof boundary

`transient` proves that a positive-length parent walk in **one snapshot**
cannot return to its starting bridge. Each parent currently has rank no
greater than its retained advertisement, and the child added a positive
cost. This implies strict descent. At triangle startup every endpoint is
Designated and there are no parent pointers. Enabling traffic immediately
on all such endpoints would create a forwarding cycle. This test of the
static roles makes no claim about the timed port state machine.

The theorem covers root identity and cost. It does not prove a network-wide
tie-break result, designated roles, a forwarding tree, or the refinement
of every `step` call, encoder and queue operation into these hypotheses.
The [static monitor](sim/progress.go) checks boot and delivered snapshots,
including provenance, pending improvements, parent links and FIFO changes.
It compares an exact global potential decrease with the local driver verdict.
The [accounting tests](sim/accounts_test.go) cover 1,032 paired inputs and
43 invalid payload lengths. These runtime checks and the independent
terminal oracle are tests. The timed, FSM, topology and fault modes can
increase rank, generate periodic traffic or discard queued information.
The delivery theorem does not apply to them.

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
| Clock and arithmetic | [Time](timers/proofs/Time.antt) covers monotone admission, skipped and simultaneous deadlines, overflow, exact age boundaries and transit age |
| Refresh and rescheduling | [Schedule](timed/proofs/Schedule.antt) covers repeated priority, record replacement and earliest deadline. [Time](timers/proofs/Time.antt) covers preserving age under a change to Max Age |
| Re-election | [Timed selection](timed/proofs/Selection.antt) proves that removing any expired record preserves the result, including cost errors, and reduces the winner to election over eligible vectors |
| State returned by step | [Timed transition](timed/src/lib.rt) guarantees monotone time and preservation of the input state on failure |
| Phase safety | [Gate](gate/proofs/Safety.antt) proves immediate blocking and disable, both waiting intervals, retiming and checked deadline arithmetic |
| Per-port permissions | [drive](timed/src/lib.rt) ties learning and forwarding to the returned phase. Forwarding implies learning, which requires an enabled Root or Designated port. Entering Forwarding requires a completed Learning interval |
| FSM clock and errors | [Combined scan](timed/proofs/Schedule.antt) adds gate deadlines to the earliest bridge timer. The machine step preserves the input on error and never moves time backwards |
| TCN and TCA | [Signal](change/proofs/Signal.antt) covers decoding the TCN prefix, root window restart and expiry, initial send, retry timing, cancellation and per-role acknowledgement eligibility |
| Dynamic entries | [Ageing](fdb/proofs/Safety.antt) gives exact expiry, a checked next deadline and the active lifetime. [Learning](fdb/proofs/Learning.antt) proves freshness after update by induction over the table |
| Topology step | [change::step](change/src/lib.rt) preserves the input on error and never moves the clock backwards |

The signal proofs reason about a local event given detection, role,
acceptance and acknowledgement inputs. With no fresh detection, TCA
stops a retry. A new detection can require another notification in the
same step. The executable `same_path` predicate compares four identifiers.
The `notify` postconditions guarantee that a successful path change with
an outstanding retry and a nonzero parent sends to that parent and sets
the next deadline to the current tick plus 512, even with TCA set.
The Go checker separately reads the upstream identity from the retained
wire messages. These lemmas do not prove that a packet reaches a particular
bridge or that every transmission in a network trace is correct.

The [FDB contracts](fdb/src/lib.rt) connect the scans to validation,
removal, insertion and update on a list. The freshness lemma states that
each output entry is live and that any retained entry for the learned MAC
has the observation's port and timestamp. It allows an absent key when the
table is full. Ordering, uniqueness preservation, and the mapping of port
permissions to table updates are checked separately by tests.

The gate proof includes an inductive bound. Start in Disabled or Blocking at
tick *s*. Let *d* be a common lower bound on every active Forward Delay.
The base case and preservation lemma apply to any number of successful
monotone local transitions. Forwarding requires a tick of at least *s + 2d*.
This bound permits profile changes. A shorter delay can finish the current
phase immediately, with a fresh interval required for the next phase.

The proof assumes the caller starts with the prescribed initial gates and
uses the returned state. A fabricated Forwarding snapshot carries no history
of its waits. The per-port contract takes the role and enable bit as inputs.
The mapping of the whole election vector to all controls, serialization,
and forwarding safety across bridges are outside that contract.

The [timer contracts](timers/src/lib.rt) use mathematical naturals with
explicit representability checks. The earliest-deadline lemma holds at every
tick. It identifies when all active timers are still in the future. The
[loop invariants](timed/proofs/Invariants.antt) connect the executable scans
to that model and the live projection. The timed `selected` lemma consumes
the same `elect` equation established by the election library's `minimum`
lemma. These proofs are checked within their respective libraries. They
cover election on a snapshot. The event sequence producing that snapshot,
including Hold coalescing and switching timer profiles, is tested separately.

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
cost, roles and every ordered queue. Time has no effect in static mode.
Reachable terminal states must satisfy the oracle and replay checks. One
predecessor per visited state supplies a shortest replay prefix.

The [timed search](sim/temporal.go) also records local and global clocks,
active profiles, deadlines, pending flags, and delivery times. It follows
the [scheduler](sim/schedule.go) with one tick per hop, timers first in
bridge index order, then all choices of simultaneous FIFO heads. It stops
when nothing else is due through tick 1152. Future Hello events remain
scheduled. No arbitrary link delays or permutations of timer order are
included. In FSM mode the state key also records phases, phase start and
deadline ticks, and both control bits. Search continues through tick 7808
to include the second Forward Delay. The two silence windows and local
administrative changes are separate tests.

Topology mode extends the state key with notification timers, TC, pending
acknowledgements, the MAC table and the reported ageing interval. The
bounded search stops at tick 18048. It covers BPDU traffic and timer
events on the three intact networks. It introduces no source observations
or link changes. The horizon assertion checks the forwarding tree. It
does not require every notification timer to have stopped.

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
this particular forwarding multigraph is a tree. Static replay reapplies
delivered messages to the settled snapshot and checks for no change.

[Timed replay](sim/schedule_test.go) runs the same choices from boot and
compares affected states and ordered transmissions at each event. The
timed graph tests check settled snapshots with the independent oracle.
In `root-timeout` and `backup`, channel 0 suppresses sends in [1536, 7168).
The last successful Hello reaches the receiver at tick 1025. Targeted
checks cover the instant before and at expiry (6145), the end of the gap,
and recovery. [Driver tests](sim/timed_driver_test.go) also isolate backup
promotion without a simultaneous refresh, probe genuine and spurious
overflow near the clock limit and exercise returned local BPDUs. A matrix
of four old limits, four new limits and two initial ages checks 32 changes
against the backup's original arrival tick. Each resulting state is fed
back into the driver at the same tick to check that it remains usable.

The [Go FSM checker](sim/fsm.go) independently calculates the expected
phase and controls from each observed election. At the final horizon the
oracle checks each endpoint's forwarding bit against its role and checks the
resulting graph. [Boundary tests](sim/fsm_test.go) exercise simultaneous
expiry, disabling the root port, restoring a preferred path, shorter and
longer delays, bad snapshots and near-limit clocks.

The [topology scenarios](sim/change_scenarios.go) disable both ends of
one link at tick 18560 and restore them at 37056. They check both
components of the split chain, the surviving parallel link and the
repaired trees. The third case drops the first TCA on a three-bridge
chain and checks that TCN is retried at tick 8192. Each scenario
requires a settled forwarding tree and cleared TC, retry and TCA by
tick 60032. [Driver tests](sim/change_driver_test.go) also cover
age-suppressed replies, port role changes, coincident expirations, a
full table, MAC moves and overflow. An [independent Go map](sim/change.go)
checks the returned sorted entries against each observation and both age limits.

There are fourteen negative controls. Seven make deliberately false claims
about cost, tie-breaking, byte order, deadline overflow, the Max Age
boundary, a stale winner and early forwarding. The two topology controls
claim that TCA leaves a retry armed and that an entry is live at its exact
expiry tick. The [static progress control](tests/bad_progress/src/main.rt)
claims a bridge can replace a delivered frame without improving its rank.
The [rapid control](tests/bad_rapid/src/main.rt) claims a waiting
Designated port can take the fast path without a matching echo.
The [lease control](tests/bad_lease/src/main.rt) claims a peer is fresh at expiry.
The [guard control](tests/bad_guard/src/main.rt) claims a latched guard can clear without reset.
The [cable control](tests/bad_recovery/src/main.rt) claims one open end suffices.
Each must fail at its own postcondition.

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
receipt for that commit. Set `STP_REQUIRE_CACHE=1` to require the
pinned positive targets to be up to date when validating an existing build. Retain the original outputs. Reuse a matching
receipt after checking the evidence instead of regenerating a released build.

The hosted [workflow](.github/workflows/ci.yml) checks the PR head or main push
and runs the portable Go checks. The separate required commit status
`rattle/stand` attests the isolated run after inspection of its logs, commit
and proof manifest. `Independent review` records a separate review of that
head. A successful portable job alone conveys neither of those results.
An incremental `.dev` run is for diagnostics only. A release also requires
the [external consumer](ci/consumer.sh) to import the exact source archive
by SHA-256 and run a verified client. The same script runs the archived Go
simulator against the pinned stand driver, exercises the rapid handshake
and replays the mixed JSON plan.

## Per-event comparison

The [Go timed reference](sim/live_reference.go) elects a root by comparing
five-element integer keys, advances local deadlines and gates, and builds
wire bytes independently of the driver codec. The [migration reference](sim/mixed_reference.go)
translates Configuration frames and models per-port hold, probes, pending
proposals, edge and guard policy. Both use the Go snapshot types.

Every event submitted by the timed RSTP and migration network schedulers is
checked before delivery of its outputs. A mismatch reports the first event,
clock, ingress, epoch, input payload, expected and actual snapshots, errors
and ordered transmissions. Driver replay still checks determinism. Use the
reported case or seed to repeat the prefix. The comparison includes every
port's retained BPDU, role, learning and forwarding state, flush request,
generation and deadlines.

The reference domain starts at a clean initial bridge and follows successful
events. Selected rejected input traces also compare errors. The wire driver
returns only a fault code on errors. The rollback contract remains separate
from the Go wrapper returning the input snapshot. This comparison does not
cover arbitrary forged snapshots, other driver kinds or IEEE conformance.
Run the portable TestReferenceTrace and the isolated TestAudit, TestLiveDriver,
TestMixedDriver, TestLiveNetworks and TestMixedNetworks tests.

### Redundant attachments to one segment

In the kind 14 experiment all the ports of one bridge share a segment.
For the same first ID and elected root port, `one-attachment` shows
uniqueness among ports with an eligible role. `lan-inactive` shows that
a successful transition for any other role leaves learning and forwarding
off. These lemmas assume a common atomic snapshot and distinct IDs. They
do not prove physical atomicity, peer liveness or multi-segment safety.

[TestSegment](sim/attachment_test.go) checks every prefix of each local
permutation of five initial frame deliveries at three bridges with two
ports each. Each of the 978 prefixes is advanced through two delays. A
separate path checks that changing to a lower-cost root port first closes
the old attachment. [TestMixedDownstream](sim/migration_driver_test.go)
checks classic TX, continued refresh and the eventual expiry of a silent
peer. The mixed profile still requires peer observations.

## Shadow and extended runs

The Linux test records ingress at the bridge-facing end of the veth in
the isolated guest. The shadow runner checks the two observed elections
by replaying that capture, separately from the existing reverse-direction
payload check. It reports SHADOW_STP_OK only on successful comparison.
Kernel STP supplies Configuration BPDUs. The RSTP events, generation changes,
repeated cuts, malformed traces and expiry in TestShadow are synthetic.
A separate classic run resets the veth, confirms the local root and
captures three distinct ingress sources at approximately 2, 17 and 32
seconds. The guest reads tap0's brport/state and looks up those sources
in br0's binary brforward records. The first source must be absent in
Listening. The next two must appear on port 1 in Learning and Forwarding.
Disabling the port must remove the last source. CLASSIC_PORT_FDB_OK
requires all four observations and successful [replay](DESIGN.md#classic-port-and-fdb-observations).
TestClassicShadow also checks both exact Forward Delay boundaries and
rejects altered phases, MACs, timestamps, FDB entries and truncated traces.

**Two ports.** The [guest](guest/pair_linux.go) adds a second veth pair,
then brings up both ports with distinct addresses. Every unicast probe
has a unique payload. The fixture captures ingress on the corresponding
tap and checks the full frame at the far peer, allowing 500 ms for a match.
It checks suppression in Listening and Learning, unknown unicast flooding,
both known paths and filtering on the same port.

The fixture sets the Linux bridge ageing time to 15 seconds before
learning the two test addresses, during the classic TC window. It checks
the configured value, reads brforward, refreshes only the second source,
and uses the iproute2 `bridge` utility to confirm the first binding
disappears from the Netlink dump. The next packet must reach the peer.
The absence of an entry in brforward alone is insufficient. In a control
run without the explicit ageing setting on 6.12.122+deb13-amd64, brforward
omitted the entry at 51 seconds while Netlink still listed it at 62 seconds.
The test does not establish the same latency under default settings.
TestPairShadow exercises the model's exact 15 and 300 second boundaries.

**Selective flush.** Captured Proposal and Agreement frames establish
two learning ports in the rapid replay. The guest sees two data sources.
A control BPDU without TC must preserve both bindings. The same vector
with TC triggers a port-specific Linux flush in the isolated guest
fixture. The upstream source must survive and the downstream one must
disappear, then return on relearning. The driver and independent Go
transition must agree on each flush prediction. This compares the
predicted effect with a real Linux FDB on a fixed topology. The kernel
still runs classic STP and the fixture supplies the TC handler.

The stand requires TWO_PORT_AGEING_OK and RSTP_FLUSH_OK after replay.
Extract the traces with `sed -n 's/^PAIR //p' stand.log > pair.txt`
and `sed -n 's/^FLUSH //p' stand.log > flush.txt`. See the
[record formats](DESIGN.md#two-port-forwarding-and-ageing).

On the isolated stand with the pinned STP_DRIVER, run
`go test -tags extended -run '^TestExtended$' -count=1 -timeout=75m -parallel=4 -v ./sim`.
This opt-in campaign covers seeds 1 through 10000 per mode in disjoint
blocks of 1000 with an independent driver per block. The default stand
receipt covers its own 1000-case series. Retain the extended log separately
and check the nine summaries for every seed block.

### Notification across a migration boundary

[TestMixedNotification](sim/mixed_tc_test.go) injects a downstream TCN
into a classic branch. It routes the real upstream notification, delayed
acknowledgement and subsequent Configuration BPDU from the topology
driver. The classic root acknowledges only the notifying branch. The mixed
bridge on the other branch receives TC without TCA, requests a flush on
its rapid port and later re-probes its classic ingress. The Go migration
reference checks each mixed event.

This scenario covers propagation from a classic subtree into migration.
The two classic bridges handle TCN retry and acknowledgement. Kind 11
still cannot originate or acknowledge TCN on its own.
