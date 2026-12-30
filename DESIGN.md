# Static and timed STP elections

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
with an explicit gap in one direction of delivery. Neither mode restarts a
bridge during delivery or changes the physical graph.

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
Forward Delay is carried in the BPDU. Listening and learning are future work.
The model does not process topology change flags or implement TCN.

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

After quiescence the simulator treats a link as active if neither endpoint is
Blocked. These roles describe the computed tree. They do not implement the
listening, learning or forwarding state transitions of a real bridge.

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

Encoding emits 35 bytes. Decoding requires at least 35, protocol and type zero,
a nonzero port number and Message Age below Max Age. Following §9.3.3, receive
ignores trailing bytes and version. Reserved flag bits are masked. The port
number check enforces the local profile. Only valid canonical values satisfy
the round-trip theorem. Arbitrary accepted byte strings may normalize.

## Simulator boundary

The Go caller keeps a single [driver](driver/src/main.rt) process open. It
provides the entire state on every request. This permits branching the same
snapshot in a state search and avoids a foreign-code assumption in Rattler.

Each binary frame has a big-endian u32 prefix. The high bit selects timed
requests and is always clear on responses. Payload lengths are bounded by
65535. Static frames retain the v0.1.0 representation.
A request consists of a bridge ID, u8 port count and one record per port
(ID, receive cost, u8 presence, 35 bytes zeroed when absent). The event follows
as u8 kind, u64 tick, u16 ingress, u16 byte length and payload. Start uses
kind 0, zero ingress and empty payload. Receive uses kind 1. Diagnostic kind 2
decodes and re-encodes a payload without changing state.

The response starts with a status byte. Invalid (1) and Overflow (2) have no
body. Success (0) returns the state, root ID, u32 cost, u16 root port, one
byte per role (Blocked 0, Root 1, Designated 2), u8 send count and pairs of
port ID and 35-byte payload. Diagnostic success returns just the canonical
payload after status. Truncated frames or I/O errors terminate the driver.

Timed requests and responses extend the state after the port records
with a started flag (u8), current tick and Hello deadline (u64), then
active Max Age, Hello Time and Forward Delay (u16). For each port append
the expiry and Hold deadlines (u64) and a pending flag (u8). A successful
response inserts the next deadline (u64, zero if idle) between this state
and the actions. Timed mode adds kind 3 for Advance with empty payload
and ingress zero. Kind 2 is reserved for the static diagnostic.

The [Go scheduler](sim/schedule.go) delivers each queued frame one tick
after transmission. It resolves simultaneous timer events by bridge index,
then chooses among eligible FIFO heads. A replay prefix contains those
choices in order. A fixed scenario or seed determines the remaining choices.

The [oracle](sim/oracle.go) computes shortest paths directly on the initial
graph with 64-bit distances. Its tie-breaks use graph endpoints. No Go code
chooses a bridge role on behalf of the implementation.
