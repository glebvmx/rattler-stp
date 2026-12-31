// SPDX-License-Identifier: Apache-2.0
//go:build linux && amd64

package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/glebvmx/rattler-stp/observe"
)

type endpoint struct {
	index, peer, tap int
}

func (p endpoint) close() {
	syscall.Close(p.tap)
	syscall.Close(p.peer)
}

func openEndpoint(n string) endpoint {
	index, err := strconv.Atoi(read("/sys/class/net/peer" + n + "/ifindex"))
	check(err)
	return endpoint{index, openPacket("peer" + n), openPacket("tap" + n)}
}

// A unique payload distinguishes repeated probes to the same destination.
// Only a matching inbound packet on the opposite peer counts as delivery.
func received(fd int, frame []byte) bool {
	var buf [2048]byte
	end := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(end) {
		n, from, err := syscall.Recvfrom(fd, buf[:], 0)
		if err == syscall.EINTR || err == syscall.EAGAIN {
			continue
		}
		check(err)
		addr, ok := from.(*syscall.SockaddrLinklayer)
		if ok && addr.Pkttype != syscall.PACKET_OUTGOING && bytes.Equal(buf[:n], frame) {
			return true
		}
	}
	return false
}

func (p endpoint) probe(src, dst []byte, seq byte) []byte {
	frame := make([]byte, 60)
	copy(frame, dst)
	copy(frame[6:], src)
	frame[12], frame[13], frame[14] = 0x88, 0xb5, seq
	var addr [8]byte
	copy(addr[:], dst)
	check(syscall.Sendto(p.peer, frame, 0, &syscall.SockaddrLinklayer{Ifindex: p.index, Protocol: ethAll, Halen: 6, Addr: addr}))
	if !received(p.tap, frame) {
		panic("missing ingress probe")
	}
	return frame
}

func lookup(mac []byte) uint16 {
	table, err := os.ReadFile("/sys/class/net/br0/brforward")
	check(err)
	port, err := fdbPort(table, mac)
	check(err)
	return port
}

// The brforward view can hide expired entries before the forwarding
// lookup stops using them. Check the kernel's netlink dump independently.
func inKernel(mac []byte) bool {
	target := strings.ReplaceAll(fmt.Sprintf("% x", mac), " ", ":")
	out, err := exec.Command("/sbin/bridge", "fdb", "show", "br", "br0", "brport", "tap0", "dynamic").Output()
	check(err)
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == target {
			return true
		}
	}
	return false
}

func observePair(superior []byte) {
	run("ip", "link", "add", "name", "tap1", "type", "veth", "peer", "name", "peer1")
	run("ip", "link", "set", "dev", "tap1", "address", "02:00:00:00:00:04")
	run("ip", "link", "set", "dev", "tap1", "master", "br0")
	run("ip", "link", "set", "dev", "tap1", "type", "bridge_slave", "cost", "4")
	run("ip", "link", "set", "dev", "peer1", "up")
	clock := observe.StartClock()
	for _, dev := range []string{"tap0", "tap1"} {
		run("ip", "link", "set", "dev", dev, "up")
	}
	ends := [2]endpoint{openEndpoint("0"), openEndpoint("1")}
	defer ends[0].close()
	defer ends[1].close()
	wait := func(sec uint64) {
		for clock.Ticks() < sec*256 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	mac := func(n byte) []byte { return []byte{2, 0, 0, 0, 2, n} }
	var seq byte
	frame := func(i int, src, dst []byte) {
		seq++
		p := ends[i]
		packet := p.probe(src, dst, seq)
		tick := clock.Ticks()
		delivered := received(ends[1-i].peer, packet)
		fmt.Printf("PAIR %d frame %04x %x %x %t %d\n", tick, 0x8001+i, src, dst, delivered, lookup(src))
	}
	fmt.Printf("PAIR CLASSIC2 %016x 8001/4 8002/4\n", uint64(localID))
	wait(2)
	frame(0, mac(1), mac(9))
	wait(17)
	frame(0, mac(2), mac(9))
	wait(32)
	if read("/sys/class/net/br0/bridge/topology_change") != "1" {
		panic("missing classic TC window")
	}
	// Match the model's 15 s TC lifetime before learning either address.
	// No table operations or timer changes between learning and expiry.
	run("ip", "link", "set", "dev", "br0", "type", "bridge", "ageing_time", "1500")
	if read("/sys/class/net/br0/bridge/ageing_time") != "1500" {
		panic("unexpected Linux ageing time")
	}
	fmt.Println("AGE_PROFILE 1500")
	a, b := mac(3), mac(4)
	frame(0, a, b)      // unknown destination
	frame(1, b, a)      // known reverse path
	frame(0, a, b)      // known forward path
	frame(0, mac(5), a) // filter a destination behind the ingress
	wait(43)
	fmt.Printf("PAIR %d fdb %x %d\n", clock.Ticks(), a, lookup(a))
	if !inKernel(a) {
		panic("missing live netlink binding")
	}
	frame(1, b, a) // refresh only b
	wait(51)
	for _, m := range [][]byte{a, b} {
		fmt.Printf("PAIR %d fdb %x %d\n", clock.Ticks(), m, lookup(m))
	}
	for inKernel(a) {
		fmt.Printf("AGE_PENDING %d %x\n", clock.Ticks(), a)
		if clock.Ticks() >= 62*256 {
			panic("expired MAC still in netlink after two Forward Delays")
		}
		time.Sleep(500 * time.Millisecond)
	}
	fmt.Printf("AGE_REMOVED %d %x\n", clock.Ticks(), a)
	frame(0, mac(5), a)
	rapidFixture(ends, superior, mac(6), mac(7))
}

// This guest supplies a fixed Linux FDB operation independently of the
// offline driver. The kernel bridge itself runs classic STP throughout.
func rapidFixture(ends [2]endpoint, superior, a, b []byte) {
	clock := observe.StartClock()
	var trace strings.Builder
	fmt.Fprintf(&trace, "RAPID2 %016x 8001/4 8002/4\n", uint64(localID))

	rx := func(i int, flags byte) {
		f := append([]byte(nil), superior...)
		f = append(f, 0)
		f[2], f[3], f[4] = 2, 2, flags
		if i == 1 {
			be.PutUint32(f[13:], 4)
			be.PutUint64(f[17:], uint64(localID))
			be.PutUint16(f[25:], 0x8002)
			be.PutUint16(f[27:], 256)
		}
		p := ends[i]
		inject(p.peer, p.index, f)
		wire, err := tap(p.tap).Receive()
		check(err)
		got, err := observe.Payload(wire)
		check(err)
		if !bytes.Equal(got, f) {
			panic("unexpected rapid ingress")
		}
		fmt.Fprintf(&trace, "%d rx %04x 0 %x\n", clock.Ticks(), 0x8001+i, got)
		// Only the isolated fixture acts on a TC from its simulated upstream.
		if i == 0 && got[4]&1 != 0 {
			check(os.WriteFile("/sys/class/net/tap1/brport/flush", []byte("1\n"), 0))
		}
	}
	rx(0, 14)
	rx(1, 120)
	for i, m := range [][]byte{a, b} {
		ends[i].probe(m, []byte{2, 0, 0, 0, 2, 9}, byte(100+i))
		fmt.Fprintf(&trace, "%d learn %04x %x\n", clock.Ticks(), 0x8001+i, m)
	}
	sample := func() {
		for _, m := range [][]byte{a, b} {
			fmt.Fprintf(&trace, "%d fdb %x %d\n", clock.Ticks(), m, lookup(m))
		}
	}
	rx(0, 60) // control without TC
	sample()
	rx(0, 61) // same vector with TC
	sample()
	ends[1].probe(b, a, 103)
	fmt.Fprintf(&trace, "%d learn 8002 %x\n", clock.Ticks(), b)
	sample()
	for _, line := range strings.Split(strings.TrimSpace(trace.String()), "\n") {
		fmt.Println("FLUSH", line)
	}
}
