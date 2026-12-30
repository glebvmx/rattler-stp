# STP elections, timers, port states and topology changes

## Protocol profile

The reference is IEEE Std 802.1D-1998, clauses 8.5–8.10 and 9.1–9.3.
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
link, then restore them. All modes keep the same port inventory. No mode
restarts a bridge during delivery.

| Field | Representation |
|---|---|
| Bridge ID | Unsigned 64 bits, priority above a 48-bit MAC address |
| Port ID | Unsigned 16 bits, priority above a port number in 1–255 |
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
and ingress zero. Kinds 2 and 7 are reserved for static diagnostics.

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
