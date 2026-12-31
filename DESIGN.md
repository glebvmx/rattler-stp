# STP elections, timers, topology changes and rapid transitions

## Protocol profile

The classic modes use IEEE Std 802.1D-1998, clauses 8.5–8.10 and 9.1–9.3.
The [1998 edition](https://community.cisco.com/kxiwq67737/attachments/kxiwq67737/6016-discussions-lan-switching-routing/461104/1/802.1D-1998.pdf#page=96)
specifies classic STP. The [2004 revision](https://ieee802.org/1/pages/802.1D-2003.html)
removed that protocol from clause 8.

One instance runs over a fixed, connected undirected multigraph of
point-to-point links. Bridge IDs are globally unique. Port numbers are unique
on one bridge. Each directed channel is reliable and FIFO. All bridges start
before delivery. The model admits parallel links and asymmetric receive costs.
The static mode omits ageing. Timed mode adds ageing and two scenarios
with an explicit gap in one direction of delivery. FSM mode adds port
controls to this schedule. Topology mode can disable both endpoints of a
link, then restore them. The [fault simulator](#fault-injection) can also
restart bridges and disrupt delivery. All modes keep the same port inventory.
The separate [RSTP experiment](#rapid-spanning-tree) changes the port number
width, frame type and forwarding procedure.

| Field | Representation |
|---|---|
| Bridge ID | Unsigned 64 bits, priority above a 48-bit MAC address |
| Port ID | Unsigned 16 bits, priority above a port number in 1–255 for classic STP or 1–4095 for RSTP |
| Port cost | Unsigned 16 bits, strictly positive |
| Root path cost | Unsigned 32 bits, addition checked before narrowing |

The simulator assigns unique IDs. Authentication and global uniqueness checks
are outside a single bridge. The library accepts numeric bridge IDs and does
not establish MAC address ownership.

## Static transition

`init(bridge, ports)` validates a fresh configuration in increasing Port ID
order. State contains the local bridge and a vector of ports. Each port holds
its ID, receive cost and best received Configuration BPDU, if any.
`step(state, event)` consumes a state and returns a state plus a result.
An error preserves the input and emits no frames.

* `Start(now)` announces the current root through every designated port.
* `Receive(now, ingress, bytes)` validates the BPDU and the ingress, checks
  cost addition, and retains a strictly better four-field advertisement.
  Equal or inferior information leaves the retained message intact.
* The result contains root ID, path cost, root port (zero for the root),
  one role per port in configuration order and transmissions in the same order.
  A change in root or cost triggers announcements through designated ports.

The timestamp is an explicit logical tick supplied by the caller. Static mode
does not consult it. Transmissions have age zero, Max Age 20 s, Hello Time 2 s,
Forward Delay 15 s and clear flags. The model deliberately omits propagation of
timer parameters and topology change processing. Static, improving information
makes a permanent best record useful here. It cannot recover from a failed link.

## Timed transition

Use the public Bazel target `//timed:timed`. Construct each port with
`timed::port(id, cost)`, then pass the sorted vector to `timed::init`.
The caller owns every complete state returned by `timed::step`. A bridge
has no background worker. Time is an unsigned 64-bit count of 1/256 s.
Internally zero denotes an inactive deadline. An event at tick zero is valid.

1. Call `Start(now)` once. The local root advertises immediately and schedules
   its first Hello. Each transmission starts a 256-tick Hold on that port.
2. Compare `next_deadline(&state)` with the next packet's timestamp. Process
   `Advance(deadline)` before any `Receive` at or beyond the deadline. Repeat
   until the packet can be delivered. An earlier advance is also valid.
3. On a timer tick, remove all expired records in Port ID order before
   selecting a winner. Resolve simultaneous Hello and Hold expirations
   against the new roles. Emit at most one BPDU per designated port in
   Port ID order. A pending transmission is cancelled on loss of that role.
4. A time regression, a skipped timer, a receive at an unprocessed deadline,
   an invalid configuration or arithmetic failure preserves the old state
   and emits no actions. Reprocess a missed deadline using the original state.

Configuration information supersedes the stored port record under §8.6.2.2.
In particular an equal update from the remote designated bridge refreshes
the timer. The receive tick plus Max Age minus Message Age gives the first
unusable tick. When this bridge is designated the comparison uses its own
advertisement. An inferior advertisement there triggers a reply subject to Hold.

| Parameter | Root default | Accepted range |
|---|---:|---:|
| Hello Time | 2 s | 1–10 s |
| Max Age | 20 s | 6–40 s |
| Forward Delay | 15 s | 4–30 s |
| Hold Time | 1 s | Fixed locally |

The timed model accepts timer profiles satisfying table 8-3 and
`2 × (Hello + 1 s) ≤ Max Age ≤ 2 × (Forward Delay − 1 s)`. The standalone
wire codec accepts a wider domain. Accepted updates on the elected root port
provide the active profile. The bridge first elects using the proposed
priority fields. Even when both advertisements have the same Max Age, a
returned local BPDU can cause a transition to the local root profile.
Using the elected profile lets the bridge calculate the new
deadline directly with the applicable limit, even near the end of the
clock range. A change to Max Age adjusts every other Message Age timer
without resetting its age. A newly promoted backup uses the active bridge
values until its next update. Becoming root restores the defaults.

Only the root runs the periodic Hello timer. An accepted root-port update
or a change of root, cost or root port also requests an advertisement.
Hold coalesces requests into a single pending flag. Transmission uses the
latest root, cost and timer values. The root sends age zero. A relay includes
elapsed time and one transit tick, suppressing any frame reaching Max Age.
The timed API propagates Forward Delay in the BPDU. The FSM API also uses it
to control user traffic.
Only topology mode processes the topology change flags and TCN.

## Port state machine

Use `//timed:timed` and `//gate:gate`. A `timed::Machine` holds an initialized
timed bridge and one `timed::initial_gate(enabled)` per port in configuration
order. Pass it to `timed::machine_step` with an explicit `timed::Input`.
Return the complete resulting snapshot on the next call. Persist it as
trusted state. Shape and timer checks cannot establish the history of a
caller-supplied snapshot.

The bridge first applies ageing, elections and timer profile changes.
It then runs [the port transition](gate/src/lib.rt) for each new role.
The resulting `Output` includes the usual elections and BPDUs plus one
`Control` per port. The two bits specify desired levels for user traffic.
The simulator models permissions only. It has no forwarding database.

| Phase | Learn addresses | Forward frames | Next transition while eligible |
|---|---|---|---|
| Disabled (0) | No | No | Requires Enable |
| Blocking (1) | No | No | Enter Listening on selection |
| Listening (2) | No | No | Enter Learning after Forward Delay |
| Learning (3) | Yes | No | Enter Forwarding after Forward Delay |
| Forwarding (4) | Yes | Yes | Stay in Forwarding |

An enabled Root or Designated port is eligible. Moving between these roles
preserves progress. Loss of eligibility immediately clears both permissions
and the running timer. Only Listening and Learning carry a start tick and a
deadline. A change to the active Forward Delay preserves elapsed time within
the current phase. An overdue Listening interval starts Learning at the
current tick, even if more than two shorter intervals have elapsed.

Use `machine_deadline` to schedule the earliest bridge or port timer.
Call `Advance` at that tick before receiving a frame or issuing an
administrative event. When information expires at a phase deadline, use the
newly elected role and profile to decide whether the phase can finish.
All transitions commit together. Errors, including deadline overflow, retain
the old machine and produce no actions.

`Disable(now, id)` removes the port's advertisement before election, clears
Hold and any pending send, and reports role Blocked with phase Disabled.
The bridge ignores that port for transmission and rejects ingress on it.
`Enable(now, id)` starts fresh with a designated advertisement request.
The Hold spacing applies within one continuously enabled interval. A
disable/enable pair can cause a fresh transmission within 256 ticks.
Both operations require a started bridge and a change to the current
administrative state. BPDUs remain available during Listening and Learning.

## Topology changes

Wrap an unstarted machine with `change::init` from `//change:change`.
Call `change::step(state, event)` and schedule `change::next_deadline` before
any external event at or after the returned tick. Use `Receive` for either
kind of BPDU. `Enable` and `Disable` continue to act on a single local port.
The caller supplies events for both ends of a physical link. The new
`Learn(now, ingress, mac)` event models observing an individual source address.
One step commits the machine, topology timers, flags and dynamic entries
together. Errors return the input snapshot without actions.

The [change model](change/src/lib.rt) follows the classic
[notification procedures](https://community.cisco.com/kxiwq67737/attachments/kxiwq67737/6016-discussions-lan-switching-routing/461104/1/802.1D-1998.pdf#page=100)
in clauses 8.6.14–8.7.7. Change detection is enabled on all ports.
Initialization clears the indication. The following events trigger detection.

* A designated port receives a Topology Change Notification (TCN).
* A port leaves Learning or Forwarding for Blocking or Disabled.
* A port enters Forwarding while the bridge has a designated port.
* A running bridge becomes root.

At the root a detection starts or restarts a 35-second window, the sum
of local Max Age and Forward Delay. The root sets TC in configurations
sent during that window. Its end tick is exclusive. A former root with an
active window reports the change to its new parent.

A non-root sends a four-byte TCN on the root port and retries every 512
ticks, the local Bridge Hello Time. Repeated detections during a pending
retry keep its deadline on the same path. Only a superseding configuration
received on the elected root port can replace TC or acknowledge earlier
work with TCA. This model reports a fresh detection even when the same
event acknowledges an older one.

The model uses a conservative rule when the upstream path changes. Its
identity consists of the local root port, root ID, sender bridge and sender
port. A bridge with an outstanding TCN sends immediately on a changed path
and starts a new retry interval. The BPDU that caused the switch cannot
acknowledge this new send. A cost or timer refresh alone preserves the path.
Classic TCA has no sequence number. Delayed acknowledgements from another
exchange on the same path cannot in general be distinguished.

An incoming TCN on a designated port also requests a Configuration BPDU
with TCA on that port. Hold can delay it. A suppressed relay at Max Age
retains the acknowledgement for the next actual transmission. Loss of
the designated role cancels it. Downstream configurations use current TC
and their own per-port TCA. TCN on a Root or Blocked port has no effect.
Reception on a disabled or unknown port is invalid.

### Dynamic MAC table

The [FDB](fdb/src/lib.rt) holds up to 255 dynamic entries sorted by MAC.
An address is a nonzero 48-bit individual address, high octet first.
The model accepts observations in Learning and Forwarding and ignores
valid observations in Listening and Blocking. It rejects invalid addresses
and unknown or disabled ingress. A full table ignores new keys but allows
refresh and movement of existing keys. Loss of learning permission removes
the local bindings immediately.

Ordinary ageing takes 300 seconds. During TC the active Forward Delay
applies. A record expires when its elapsed age reaches the limit. On a
profile change, remove entries expired under either the old or new limit
before learning, so a longer interval cannot revive an expired entry.
The scheduler omits an expiry beyond the u64 clock range and keeps the
observation tick for future changes. This is a bounded learning model.
It supplies no data-frame relay, static entries, VLANs or hardware I/O.

## Selection

Compare unsigned fields from left to right, smallest first.

| Use | Vector |
|---|---|
| Received information | Root ID, advertised cost, sender ID, sender Port ID |
| Root-port election | Root ID, advertised cost plus ingress cost, sender ID, sender Port ID, local Port ID |
| Designated-port election | Root ID, bridge path cost, bridge ID, transmitting Port ID |

The receiver considers remote advertisements for a root smaller than itself
and excludes its own messages from root selection. No eligible vector means
self as root with cost zero. The elected port has role Root. For every other
port, an absent neighbor or a better local advertisement makes the port
Designated. The remainder are Blocked. A receiving cost is added only when
forming a path candidate. An unrepresentable sum yields Overflow even for
information that would lose the election.

Static and timed checks infer active links from the roles. At the FSM
horizon both endpoints must actually permit forwarding to activate a link.

## Configuration BPDU

All fields are big-endian. Offsets count from the first byte of the BPDU
payload, without Ethernet or LLC headers.

| Offset | Bytes | Field |
|---|---:|---|
| 0 | 2 | Protocol ID 0 |
| 2 | 1 | Version, emitted as 0 |
| 3 | 1 | Configuration type 0 |
| 4 | 1 | TC in bit 0 and TCA in bit 7 |
| 5 | 8 | Root ID |
| 13 | 4 | Root path cost |
| 17 | 8 | Sender bridge ID |
| 25 | 2 | Sender port ID |
| 27, 29, 31, 33 | 2 each | Message Age, Max Age, Hello Time, Forward Delay in 1/256 s |

Configuration encoding emits 35 bytes. Decoding requires at least 35, protocol and type zero,
a nonzero port number and Message Age below Max Age. Following §9.3.3, receive
ignores trailing bytes and version. Reserved flag bits are masked. The port
number check enforces the local profile. Only valid canonical values satisfy
the round-trip theorem. Arbitrary accepted byte strings may normalize.

Topology mode also emits TCN as `00 00 00 80`. It accepts at least four
bytes with protocol zero and type 0x80, ignoring version and any suffix.

## Rapid Spanning Tree

The `rstp` mode models a cold start on full-duplex point-to-point links.
It follows the [Proposal/Agreement example and synchronization procedure](https://www.cisco.com/c/en/us/support/docs/lan-switching/spanning-tree-protocol/24062-146.html)
and the [version 2 frame and flag layout](https://www.cisco.com/c/en/us/td/docs/switches/lan/cisco_ie3010/software/release/15-0_2_se/configuration/guide/scgie3010/swmstp.pdf#page=12).
The following choices define the research profile. They narrow the set of
messages and schedules that a full implementation would have to handle.

The [codec](rstbpdu/src/lib.rt) accepts exactly 36 payload octets. Bytes
0–3 are `00 00 02 02`, byte 4 carries all eight flag bits, offsets 5–34
use the field layout above and byte 35 (Version 1 Length) must be zero.
It checks the low 12 bits of the Port ID and rejects expired information.
No Ethernet header, LLC or padding enters the codec.

The [transition](rapid/src/lib.rt) accepts three point-to-point flag combinations. Proposal
(`0x0e`) indicates a discarding Designated port. Agreement (`0x78`) carries
the Root role with Learning and Forwarding set. An Alternate
receiving an accepted Proposal acknowledges it with Agreement (0x44)
while keeping Learning and Forwarding clear. In this model an Agreement
echoes the proposal's four priority fields. There is no generation number.
Two successive proposals with identical fields are indistinguishable.
The model assumes trusted, unmodified frames in reliable directional FIFOs.
It fixes Message Age, Max Age, Hello Time and Forward Delay to 0, 5120,
512 and 3840 ticks respectively.

1. Initialize `rapid::State` with sorted, distinct Port IDs, unique nonzero
   port numbers, positive costs, no proposals, one zero gate per port,
   `started = false` and tick zero. At most 255 ports fit the driver.
   `Start(t)` sends a proposal from every Designated port and arms a delay.
2. On `Receive(t, id, bytes)`, only a Proposal can update the retained
   information. Check the path sum even for a losing proposal. Keep the
   best four-field vector and run the classic verified winner scan. The
   selected port is Root. Among the remaining ports a superior local
   vector wins Designated. A losing port that hears its own bridge is
   Backup, otherwise Alternate. Backup is exercised by a local loopback
   test. The network fixtures connect distinct bridges.
3. An accepted Proposal on the resulting Root port synchronizes the
   bridge, including on a repeat. The new snapshot forwards on Root and
   stops learning and forwarding on every other port. Each Designated
   port proposes again. Only after committing the full snapshot may the
   caller deliver these transmissions and the Agreement on the Root port.
   An error returns the old snapshot and no actions.
4. An Agreement can immediately open a waiting Designated port only on
   the matching ingress with the currently advertised root, cost, bridge
   and port. Other valid echoes have no effect on election. Alternate
   and Backup always discard. The gate representation maps phases 1 and
   2 to Discarding (blocked or waiting), 3 to Learning and 4 to Forwarding.
   Without agreement only a Designated port on the root bridge may enter
   Learning at its first deadline, and only with a retained advertisement.
   A silent port repeats the interval. After synchronization a non-root
   bridge waits for a matching echo on each Designated port. Retained
   proposals can predate the root change. Learning lasts another
   Forward Delay before forwarding. `Advance(t)` processes due gates. Serve the
   earliest nonzero deadline before a same-tick arrival. Skipped deadlines
   and backwards time are invalid. Unrepresentable deadlines return Overflow.

The [scheduler](sim/rapid_network.go) completes all exchanges at tick zero,
then advances each bridge at ticks 3840 and 7680. A separate regression
delays every initial frame through three waits on a triangle and parallel
links and then drains the queues. This cold profile has no peer expiry
after an observation. Use rstime for link changes and loss of refresh.

For a separate cold experiment on a homogeneous shared LAN, use
`rapid::step_on(state, event, true)` or driver kind 13 with the kind 9
envelope. Each bridge must have exactly one port. A second attachment could
forward before delayed self-frames identify a Backup. The transition rejects
other port counts on every event. Select the medium once and start with
a new snapshot. All ports
send Designated information (0x0c) instead of Proposals. An incoming
Proposal contributes priority information but never triggers an Agreement.
An echo cannot open a gate. Both Root and Designated use the delay path.
A change of root, cost or root port restarts the waits. This mode does
not simulate Ethernet contention or mixed port media.

For a distinct experiment with **all ports on exactly one LAN**, use
`rapid::step_lan` (kind 14, same envelope, at least one port). Choose
the profile before Start. On the root bridge only the lowest port ID is
Designated. Other attachments are Backup. Away from the root only the
selected Root port is eligible, with other attachments Alternate. Every
eligible port uses the shared delay path. A new root vector restarts both
delays. Commit all changes together before applying any transmission.
Do not use this policy for two different segments or switch profiles
within a run. Kind 13 continues to reject a second attachment.

### Migration limits

Choose the protocol before starting a run. Switching requires empty queues
and a fresh state. The classic decoder retains its original policy for the
version byte of type 0 Configuration BPDUs. It rejects type 2. The rapid
profile rejects classic Configuration and TCN payloads. An unanswered
proposal never negotiates a different wire version.
There is no automatic protocol migration, per-port medium selection or edge handling,
periodic refresh, expiry, link repair, TC propagation or FDB handling in
rapid mode. The timed, topology and fault exercises use classic STP.

## Timed RSTP recovery

[`rstime::step`](rstime/src/lib.rt) handles each event atomically. Time uses
1/256 s ticks. Serve the earliest nonzero Hello, lifetime, gate or TC deadline
by Advance before other events at that tick. Receive, Disable and Enable
target one local port. An error leaves state unchanged.

* Start schedules Hello every 512 ticks. Every enabled port advertises its
  role, including Root and Alternate as explicit heartbeats in this profile.
  A Designated advertisement replaces the previous one even if worse.
  A learning Designated port sends 0x1c before TC, with Learning set and
  Proposal clear. Other roles withdraw the peer candidate. A matching Agreement echoes the
  proposed vector. A different echo cannot extend a lifetime.
* A valid observation lasts for the lesser of three Hello intervals and
  Max Age minus received Message Age. The endpoint closes on expiry.
  An endpoint with no live peer stays Discarding even after two Forward
  Delays. Relays add 256 ticks per hop and suppress a saturated age.
  This model accounts for hops, without estimating time in transit.
* A root, cost or root-port change restarts the gates. A selected Proposal
  synchronizes the other ports before returning Agreement. A waiting
  Designated port can open on a matching echo. Otherwise a live eligible
  port waits twice for 3840 ticks. A physical cut clears both directed
  queues. Disable and Enable each advance the local generation. The
  receiver checks the generation captured on enqueue, outside the BPDU.
  FIFO, trusted point-to-point peers and discarding in-flight frames on
  link change are assumptions. A repeated identical vector within the
  same generation has no unique proposal identifier.
* A forwarding change requests a conservative dynamic flush on all ports.
  TC on a Root or Designated port requests flush on the others. Loss of
  learning also flushes that port. Eligible notified ports set TC on
  outbound frames for 1024 ticks. Each new notification restarts the window.
  Flush is an action for the caller. No live MAC table is attached.

The supported stable depth is at most 17 links from the root. Consecutive
arrivals must be strictly less than the receive lifetime apart, including
jitter. A depth-18 Root heartbeat carries age 4608 and lives for only 512
ticks. At equal deadlines expiry precedes the next Hello and closes the
Designated gate even on a lossless chain.

Driver kind 10 adds a Hello u64 and one triple of u64 expiry, generation
and TC end per port to the kind 9 snapshot before the event. Receive
prefixes 36 payload bytes with the receiving generation. The response
appends Hello and earliest deadline as u64, then each triple and a flush
byte. Zero denotes an unarmed clock. This interface expects snapshots
returned by the same profile. It does not authenticate caller state.

## Port migration

[`migration::step`](migration/src/lib.rt) wraps the timed profile. Each
port starts in rapid mode. The low eight bits of each port ID must be
nonzero and unique across all ports, including disabled ports.
The caller can configure a host-facing edge with optional BPDU Guard.
Feed the earliest deadline to Advance before same-tick network input.
The timed depth and refresh constraints still apply.

* An exact 35-byte version 0 Configuration BPDU starts or refreshes a
  768-tick hold on its own ingress. Only fixed timers and TC/TCA flag
  positions are accepted. Translate the vector to Designated information
  without Proposal or Agreement. Keep TC and ignore TCA. On downgrade
  discard the old forwarding permission and signal any loss of forwarding
  through the timed TC path. Each eligible classic port has
  two 3840-tick waits. Only classic Designated ports transmit Configuration
  frames. A legacy Root port sends no rapid heartbeat.
* While the hold lasts, rapid input cannot replace classic information.
  On expiry the mode remains classic until rapid reception. An
  Agreement arriving during a profile change cannot grant a fast open.
  A rapid Agreement can only refresh a port or open it after that port
  has sent a Proposal in its current generation. A Learning advertisement
  preserves an outstanding Proposal and cannot create one. A profile or generation
  change clears the pending bit even when Max Age suppresses TX. Repeated
  copies cannot substitute for the first outgoing Proposal.
  Explicit Mcheck on an enabled non-edge port starts a fresh rapid probe by locally
  disabling and enabling the port. This increments its generation twice,
  drops the candidate and probes when Message Age permits. Other advertisements
  can wait until the next Hello. The caller must discard queued input for
  the prior generation.
* An operational edge assumes an attached host and opens immediately.
  Its synthetic lifetime is renewed on each step. A supported BPDU
  removes unguarded edge status. On a guarded edge a recognized header
  (Configuration, TCN or rapid) instead disables the port before election.
  Only ResetGuard re-enables it. The attachment must still be safe for
  edge forwarding when reset. A down/up event cannot clear a guard trip.
* The model needs continuing peer observations on non-edge ports. A
  silent classic downstream port cannot keep a Designated gate open.
  The mixed topology test places the classic peer upstream. This profile
  does not implement classic TCN/TCA exchange, arbitrary legacy timers,
  shared media or a full standard migration state machine.

Driver kind 11 inserts one byte of flags (classic, edge, guard, tripped,
pending Proposal in bits 0 through 4) and a u64 hold deadline per port before the kind 10
event. The same records follow the response. Mcheck and ResetGuard have
inner tags 6 and 7. Stored candidate bytes use the rapid representation.
Classic TX uses a 35-byte payload followed by one padding byte in the
36-byte driver slot. The adapter removes the padding before transmission.

## Single-link recovery

The [recovery campaign](sim/recovery_network.go) runs the timed rapid
transition. A pre-cut checkpoint must match the independent forest oracle.
Freeze the forwarding tree and remove a randomly selected tree cable.
The remaining tree edges form the base forest. Its two components must
contain opposite endpoints of the sole reserve. Identify edges by cable
ID so parallel links remain distinct.

At the cut and after every scheduled event, require the cut to persist
and check that every conducting cable belongs to the base or is the
reserve. The simulator also checks acyclicity after each endpoint step.
At the horizon require every surviving cable to conduct and compare
the resulting tree, cost and parent choices with the oracle. Measure the
beginning of the last continuous interval of full connectivity through
that horizon. Keep the cut time and last role-change time separate.
If full connectivity predates the last role change, its remaining wait
is zero. The observed schedules need not use the synchronized reset of
the [conditional theorem](PROOFS.md#conditional-recovery).

Driver kind 12 takes an empty outer bridge, start tick, zero ingress and
three boolean bytes for physical presence and forwarding permissions.
The response gives one conducting bit and a u64 deadline after two Forward
Delays. Overflow returns the existing arithmetic error. These observers
never schedule events or modify the simulated topology.

## Simulator boundary

The Go caller keeps a [driver](driver/src/main.rt) process open for a run. It
provides the entire state on every request. This permits branching the same
snapshot in a state search and avoids a foreign-code assumption in Rattler.

Each binary frame has a big-endian u32 prefix. The top two request bits
select static (00), topology (01), timed (10) or FSM (11).
Responses carry a plain length. Payload lengths are bounded by
65535. Static frames retain the v0.1.0 representation.
A request consists of a bridge ID, u8 port count and one record per port
(ID, receive cost, u8 presence, 35 bytes zeroed when absent). The event follows
as u8 kind, u64 tick, u16 ingress, u16 byte length and payload. Start uses
kind 0, zero ingress and empty payload. Receive uses kind 1. Diagnostic kind 2
decodes and re-encodes a payload without changing state.

Since v0.6.0 the static simulator follows each successful network delivery
with a stateless accounting query, kind 7. It requires zero bridge ID, port
count, tick and ingress. The exact 42-byte payload contains old root (u64),
old cost (u32), new root (u64), new cost (u32), queue counts before and
after (two u64 values), then the number of sends (u16). Malformed requests
give Invalid. A well-formed query returns status 0 and one boolean byte.
The [Rattler guard](convergence/src/lib.rt) subtracts one before computing
the difference, so it never adds to an already maximal queue count.
An invalid verdict stops the simulation.

The response starts with a status byte. Invalid (1) and Overflow (2) have no
body. Success (0) returns the state, root ID, u32 cost, u16 root port, one
byte per role (Blocked 0, Root 1, Designated 2), u8 send count and pairs of
port ID and 35-byte payload. Kind 2 success returns just the canonical
payload after status. Truncated frames or I/O errors terminate the driver.

Timed requests and responses extend the state after the port records
with a started flag (u8), current tick and Hello deadline (u64), then
active Max Age, Hello Time and Forward Delay (u16). For each port append
the expiry and Hold deadlines (u64) and a pending flag (u8). A successful
response inserts the next deadline (u64, zero if idle) between this state
and the actions. Timed mode adds kind 3 for Advance with empty payload
and ingress zero. Kinds 2 and 7 remain static diagnostics.

Rapid requests use prefix bits 00 and an empty outer bridge (ID zero, no
ports). Kind 8 is a stateless codec check with zero tick and ingress. It
returns the 36 encoded octets after success. Kind 9 carries the actual event
tick and ingress, followed in its payload by the following data.

* Bridge ID (u64), port count and started bit (u8 each), previous tick (u64).
* Per port, ID and cost (u16 each), presence (u8), 36 proposal bytes (zero
  if absent), phase (u8), start tick and deadline (u64 each).
* Event kind (u8) for Start (0), Receive (1) or Advance (3). Only Receive
  supplies frame bytes and a nonzero ingress.

Kind 9 success returns that snapshot with two extra boolean bytes (learn,
forward) after each port. Then come root ID, cost, root port, one role
per port (Alternate 0, Root 1, Designated 2, Backup 3), u8 transmission
count and pairs of port ID and 36-byte frame. The [Go binding](sim/rapid_driver.go)
restores the fixed zero length octet when serializing a retained frame.

FSM requests extend the timed state with one phase (u8), start tick and
deadline (both u64) per port. The last two fields are zero outside Listening
and Learning. Events add Disable (4) and Enable (5), each with a port ID and
empty payload. A successful response contains the same extended state, then
one pair of boolean bytes (learn, forward) per port, the combined deadline
and the usual actions. Controls are observations and never feed back as inputs.

Topology mode extends the FSM state with TC (u8), root window end and
retry tick (u64 each), one pending TCA (u8) per port, an entry count (u8)
and entries containing MAC (u64), port (u16) and last observation (u64).
Zero indicates an idle timer. Learn uses kind 6, a nonzero ingress and
eight payload bytes for the MAC. A successful response places the extended
state before the usual FSM controls. They are followed by the current
ageing interval (u64), TCN port (u16), four TCN bytes only if that port
is nonzero, the combined deadline and the usual actions. The Go queue
orders configuration sends before the separate TCN.

The [Go scheduler](sim/schedule.go) delivers each queued frame one tick
after transmission. It resolves simultaneous timer events by bridge index,
then chooses among eligible FIFO heads. A replay prefix contains those
choices in order. A fixed scenario or seed determines the remaining choices.

The [oracle](sim/oracle.go) computes shortest paths directly on the initial
graph with 64-bit distances. Its tie-breaks use graph endpoints. No Go code
chooses a bridge role on behalf of the implementation.

## Fault injection

The [Go scheduler](sim/fault.go) controls the environment around the same
Rattler topology transition. It can disturb either Configuration BPDUs
or four-byte TCNs. A trace describes external inputs. Replay regenerates
the rest from cold boot, with no wall clock or live interface.

### JSON version 1

This plan cuts the first cable of a three-bridge chain, restarts bridge 1
during the split and checks both the split and repaired network.

```json
{
  "version": 1,
  "case": "chain",
  "until": 84096,
  "checks": [49280],
  "faults": [
    {"at": 18560, "kind": "partition", "target": 0, "ticks": 32768},
    {"at": 19072, "kind": "restart", "target": 1}
  ]
}
```

Use the [built-in graphs](sim/network.go) or the [chain](sim/change_scenarios.go)
as `case`. This field names the graph even when the CLI case names a fault.
Indices start at zero. Each `connect(a,b,...)` allocates the next link
number L. Channel 2L leads from a to b and channel 2L+1 from b to a.
A target names a channel, bridge or link as specified below.

| Kind | Target | Effect at the requested tick |
|---|---|---|
| drop | channel | Remove the arriving head frame |
| duplicate | channel | Insert an identical copy directly behind the head at the same tick |
| delay | channel | Hold the head for `ticks`. Keep following frames in FIFO order, even new sends |
| reorder | channel | Hold the head until the next frame on this channel arrives, then deliver that frame followed immediately by the held one |
| restart | bridge | Purge both directions of every attached cable. Discard learned state and timers. Start from the configured bridge ID, ports and costs with physically cut ports disabled |
| partition | link | Flush both directions, disable both endpoints and enable them after `ticks`. Cut multiple cables to disconnect a redundant graph |

Time uses 1/256 seconds. At each tick the scheduler processes due timers in
bridge order, then automatic repairs, then listed faults in file order,
then arrivals by lowest channel number. Repairs at the same tick follow
the order of the original cuts. A bridge restart takes no simulated time.
Link changes apply to both endpoints before the next arrival. The model
keeps the original packet bytes during delays. There is no corruption,
manual Message Age adjustment or application traffic.

Use a UTF-8 file up to 64 KiB. All keys in the example are required except
`checks` and per-event `ticks`. Only delay and partition take a positive
duration. Other events use zero. Faults must be in nondecreasing order at
ticks 1 through `until` (at most 200000). Delays and cuts must end within
that interval. Overlapping cuts on one link are invalid. There can be up
to 64 faults and 64 strictly increasing checks inside (0, until).
The simulator rejects unknown or repeated keys, impossible targets and
packet faults without an arrival at the specified instant. A pending swap
reserves its channel until the next arrival. An interrupted or incomplete
swap invalidates the run.
After a failed checkpoint the scheduler remembers the first diagnostic
and continues through the horizon. An invalid later intervention takes
precedence, including when trying a shorter trace during reduction.

### Observations and replay

Checkpoints run after all events at each requested tick and at `until`.
The [oracle](sim/fault_oracle.go) discovers connected components from
the physical cuts and projects the configured IDs and costs onto each.
It checks the selected root, paths, designated roles, port states and
forwarding tree of every component, including isolated bridges. Cut
endpoints must stay disabled. TC, outstanding retries and pending TCA must
be clear at each checkpoint. Periodic traffic may still be in transit.
The last check includes all repairs.

Each pass uses a fresh process of the trusted, terminating stand driver.
After closing the request stream, the simulator requires immediate EOF
on the response stream and a successful process exit. A process that
hangs requires an external timeout, as in the stand test suite.
Each valid plan runs twice from boot. The printed SHA-256 covers ordered
bridge inputs, observed states and actions, then the final snapshot and
queues. The simulator compares step counts, digests and diagnostics.
Replay uses the JSON plan, so retaining the seed is optional. Use
the same simulator version and driver.

Only two completed runs with identical results establish a reproducible
checkpoint failure. Invalid input, a driver error or replay divergence
stops the run without writing a counterexample. For a confirmed failure
the simulator writes `full.json` under a fresh temporary directory,
prints the path and tries deleting
contiguous groups of faults and finally individual faults, keeping the
graph, checks and times fixed. Only the same diagnostic counts. Invalid
candidates are discarded only when both passes reject them identically.
A driver error or a replay discrepancy during reduction leaves the
confirmed original without publishing a reduced file.
The resulting `minimal.json` is one-deletion
minimal under this criterion. A different combination can be shorter.
The explicit `-save` option writes a successful plan to a new file.

## Offline Linux observation

The Go [observation interfaces](observe/observe.go) separate time and
frame receipt from three prediction sinks. The recorder removes Ethernet
and LLC framing and keeps the BPDU payload. The [shadow runner](sim/shadow.go)
has no interface to transmit a packet, change a port or flush the kernel
FDB. It compares the driver with Go on each migration event and checks
observed root ID, root port number and root path cost. The first mismatch
terminates the run with its trace line. Predictions are written to stdout.

Run `go run ./sim -mode shadow -replay trace.txt` with the matching
STP_DRIVER. The first line is `STP1 bridge port/cost ...` with hexadecimal
bridge and sorted port IDs and decimal costs. The rest of the file contains
ordered records, one per line. Time starts at zero in 1/256 s ticks.

| Record | Meaning |
|---|---|
| `tick rx port epoch payload` | Receive a hexadecimal BPDU on a hex port ID with a decimal link generation |
| `tick down port` or `tick up port` | Change a simulated link and increment its generation |
| `tick root bridge number cost` | Compare a hex root ID and decimal port number and path cost, both zero at the root |

The runner services deadlines before same-tick input, requires a final
election check and limits a run to 100,000 transitions. Replay starts
from clean non-edge ports. Captures must include a complete input history.
The isolated guest uses a separate listener on tap0 and records the kernel
election after the two test offers. The fixture controls only its own veth
inside a NIC-less VM. Extract the replay file from the stand output with
`sed -n 's/^SHADOW //p' stand.log > trace.txt`.

### Classic port and FDB observations

The same shadow command accepts a separate one-port trace, extracted with
`sed -n 's/^CLASSIC //p' stand.log > classic.txt`. Its header is
`CLASSIC1 bridge port/cost` with the same units and radix as STP1.
Replay starts with a fresh classic topology driver and no peer. Each
input must be followed by a sample of the affected source MAC.

| Record | Meaning |
|---|---|
| `tick source mac` | Observe a source address on ingress, written as 12 hex digits |
| `tick down` | Disable the simulated port and check the last observed MAC |
| `tick sample state mac number` | Compare the Linux port state and learned port number, zero if the MAC is absent |

Linux state numbers 0 through 4 mean Disabled, Listening, Learning,
Forwarding and Blocking respectively. The [replay](sim/classic_shadow.go)
translates those values to model phases and checks each MAC against the
driver's dynamic table. The classic port number is the low byte of the
Port ID. Samples never populate that table. Classic records
are separate from migration because only the classic topology driver
tracks individual MAC addresses. The two traces have independent clocks.

### Two-port forwarding and ageing

Extract `PAIR` lines without their prefix and replay them with
`go run ./sim -mode shadow -replay pair.txt`. The header
`CLASSIC2 bridge port/cost port/cost` uses the same encoding as CLASSIC1.
Both ports start enabled, with no peer advertisements. This experiment
handles dynamic unicast addresses on a single untagged LAN per port.

| Record | Meaning |
|---|---|
| `tick frame ingress source destination delivered number` | Captured frame, delivery on the opposite peer (true or false) and source FDB port number, zero for absence |
| `tick fdb mac number` | Read a binding without learning or refreshing it |

The driver handles timers, the two gates and source learning. The
[Go replay](sim/pair_shadow.go) predicts delivery from that state.
Both gates must forward. A frame destined for a MAC behind its ingress
is filtered. All other unicast destinations use the opposite port.
Both MACs are 12 hex digits. A lookup never refreshes a destination.
A source refresh moves its expiry, and learning on a new port moves its
binding. Simultaneous deadlines run before a new frame.

### RSTP flush observations

Extract the `FLUSH` lines and remove that prefix for a separate
`RAPID2 bridge port/cost port/cost` trace. Use the same replay command.
This profile combines rapid `rx` events with `tick learn port mac` for a
captured source and `tick fdb mac number` for an observation. The trace
must end in an FDB check. Its horizon is 1024 ticks to isolate flushes
from ordinary ageing. Only learning-enabled ports accept sources.
The observer keeps a short-lived map of these bindings. A flush
prediction removes bindings on the affected port, preserving enough
history to reject a check for an address never seen in this trace.

The Linux exercise uses the guest's own TC handler on a fixed topology.
The offline replay never controls the kernel. It checks the driver's
per-port actions against the Go model, then compares their predicted
effect with the guest FDB.
