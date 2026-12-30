# Static STP elections

## Protocol profile

The reference is IEEE Std 802.1D-1998, clauses 8.6.8–8.6.11 and 9.1–9.3.
The [1998 edition](https://community.cisco.com/kxiwq67737/attachments/kxiwq67737/6016-discussions-lan-switching-routing/461104/1/802.1D-1998.pdf#page=96)
specifies classic STP. The [2004 revision](https://ieee802.org/1/pages/802.1D-2003.html)
removed that protocol from clause 8.

One instance runs over a static, connected undirected multigraph of
point-to-point links. Bridge IDs are globally unique. Port numbers are unique
on one bridge. Each directed channel is reliable and FIFO. All bridges start
before delivery. The model admits parallel links and asymmetric receive costs.
There is no packet loss, ageing, restart during delivery or reconfiguration.

| Field | Representation |
|---|---|
| Bridge ID | Unsigned 64 bits, priority above a 48-bit MAC address |
| Port ID | Unsigned 16 bits, priority above a port number in 1–255 |
| Port cost | Unsigned 16 bits, strictly positive |
| Root path cost | Unsigned 32 bits, addition checked before narrowing |

The simulator assigns unique IDs. Authentication and global uniqueness checks
are outside a single bridge. The library accepts numeric bridge IDs and does
not establish MAC address ownership.

## Transition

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

The timestamp is an explicit logical tick supplied by the caller. This version
does not consult it. Transmissions have age zero, Max Age 20 s, Hello Time 2 s,
Forward Delay 15 s and clear flags. The model deliberately omits propagation of
timer parameters and topology change processing. Static, improving information
makes a permanent best record useful here. It cannot recover from a failed link.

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

Each binary frame has a big-endian u32 payload length bounded by 65535.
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

The [oracle](sim/oracle.go) computes shortest paths directly on the initial
graph with 64-bit distances. Its tie-breaks use graph endpoints. No Go code
chooses a bridge role on behalf of the implementation.
