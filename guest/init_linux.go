// SPDX-License-Identifier: Apache-2.0
//go:build linux && amd64

// PID 1 in a disposable, NIC-less guest. All traffic stays on local veth pairs.
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/glebvmx/rattler-stp/observe"
)

const (
	localID = 0x8000020000000002
	ethAll  = 0x0300 // htons(ETH_P_ALL) on amd64
)

var (
	group = []byte{1, 0x80, 0xc2, 0, 0, 0}
	llc   = []byte{0, 38, 0x42, 0x42, 3}
	be    = binary.BigEndian
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func read(path string) string {
	b, err := os.ReadFile(path)
	check(err)
	return strings.TrimSpace(string(b))
}

func run(tool string, args ...string) {
	if b, err := exec.Command("/sbin/"+tool, args...).CombinedOutput(); err != nil {
		panic(fmt.Sprintf("%s %v: %v %s", tool, args, err, b))
	}
}

func offer(line string) []byte {
	payload, err := hex.DecodeString(line)
	check(err)
	if len(payload) != 35 || be.Uint32(payload) != 0 || payload[4]&0x7e != 0 ||
		be.Uint32(payload[13:]) != 0 || be.Uint64(payload[5:]) != be.Uint64(payload[17:]) ||
		payload[26] == 0 || !bytes.Equal(payload[27:], []byte{0, 0, 20, 0, 2, 0, 15, 0}) {
		panic("expected classic root Configuration BPDU with default timers")
	}
	return payload
}

func inject(fd, index int, p []byte) {
	frame := make([]byte, 60)
	copy(frame, group)
	copy(frame[6:], p[19:25]) // use the sender bridge MAC on the wire
	copy(frame[12:], llc)
	copy(frame[17:], p)
	frame[13] = byte(len(p) + 3)
	check(syscall.Sendto(fd, frame, 0, &syscall.SockaddrLinklayer{
		Ifindex: index, Protocol: ethAll, Halen: 6, Addr: [8]byte{1, 0x80, 0xc2},
	}))
}

func capture(fd int) []byte {
	var frame [2048]byte
	end := time.Now().Add(8 * time.Second)
	for time.Now().Before(end) {
		n, from, err := syscall.Recvfrom(fd, frame[:], 0)
		if err == syscall.EINTR || err == syscall.EAGAIN {
			continue
		}
		check(err)
		addr, ok := from.(*syscall.SockaddrLinklayer)
		if !ok || addr.Pkttype == syscall.PACKET_OUTGOING || n < 52 ||
			!bytes.Equal(frame[:6], group) || !bytes.Equal(frame[12:17], llc) {
			continue
		}
		p := frame[17:52]
		if be.Uint32(p) == 0 && be.Uint64(p[5:]) == localID && be.Uint32(p[13:]) == 0 &&
			be.Uint64(p[17:]) == localID && be.Uint16(p[25:]) == 0x8001 {
			return p
		}
	}
	panic("Linux bridge did not advertise itself as root")
}

// Observe ingress independently on the bridge end of a veth pair.
type tap int

func (fd tap) Receive() ([]byte, error) {
	var frame [2048]byte
	end := time.Now().Add(4 * time.Second)
	for time.Now().Before(end) {
		n, from, err := syscall.Recvfrom(int(fd), frame[:], 0)
		if err == syscall.EINTR || err == syscall.EAGAIN {
			continue
		}
		if err != nil {
			return nil, err
		}
		addr, ok := from.(*syscall.SockaddrLinklayer)
		if ok && addr.Pkttype != syscall.PACKET_OUTGOING && n >= 6 && bytes.Equal(frame[:6], group) {
			return frame[:n], nil
		}
	}
	return nil, fmt.Errorf("missing ingress BPDU")
}

func expectRoot(trace observe.TraceRecorder, want uint64, port, cost string) {
	const dir = "/sys/class/net/br0/bridge/"
	end := time.Now().Add(2 * time.Second)
	for {
		raw := read(dir + "root_id")
		id := strings.ReplaceAll(raw, ".", "")
		p, c := read(dir+"root_port"), read(dir+"root_path_cost")
		if id == fmt.Sprintf("%016x", want) && p == port && c == cost {
			check(trace.Election(raw, p, c))
			fmt.Printf("LINUX_ROOT=%s port=%s cost=%s\n", id, p, c)
			return
		}
		if time.Now().After(end) {
			panic(fmt.Sprintf("root %s/%s/%s, want %016x/%s/%s", id, p, c, want, port, cost))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// brforward exposes Linux __fdb_entry records on this amd64 guest.
// Only look up the probe source. Local and unrelated entries are not evidence.
func fdbPort(table, mac []byte) (uint16, error) {
	if len(mac) != 6 || len(table)%16 != 0 {
		return 0, fmt.Errorf("invalid brforward record size")
	}
	var port uint16
	for len(table) > 0 {
		entry := table[:16]
		table = table[16:]
		if !bytes.Equal(mac, entry[:6]) {
			continue
		}
		if port != 0 || entry[7] != 0 {
			return 0, fmt.Errorf("ambiguous or local probe MAC %x", mac)
		}
		port = uint16(entry[6]) | uint16(entry[12])<<8
		if port == 0 {
			return 0, fmt.Errorf("missing FDB port for %x", mac)
		}
	}
	return port, nil
}

func openPacket(device string) int {
	ingress, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, ethAll)
	check(err)
	tapIndex, err := strconv.Atoi(read("/sys/class/net/" + device + "/ifindex"))
	check(err)
	check(syscall.Bind(ingress, &syscall.SockaddrLinklayer{Ifindex: tapIndex, Protocol: ethAll}))
	check(syscall.SetsockoptTimeval(ingress, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &syscall.Timeval{Usec: 200000}))
	return ingress
}

// Start a fresh single-port classic run after the migration experiment.
// Wait well inside each Forward Delay interval, away from kernel timer jitter.
func observeData(fd, index int) {
	const state = "/sys/class/net/tap0/brport/state"
	run("ip", "link", "set", "dev", "tap0", "down")
	if read(state) != "0" {
		panic("tap0 still active")
	}
	clock := observe.StartClock()
	run("ip", "link", "set", "dev", "tap0", "up")
	if read("/sys/class/net/br0/bridge/root_id") != "8000.020000000002" {
		panic("stale root after restart")
	}
	ingress := openPacket("tap0")
	defer syscall.Close(ingress)
	fmt.Printf("CLASSIC CLASSIC1 %016x 8001/4\n", uint64(localID))
	sample := func(mac []byte) {
		table, err := os.ReadFile("/sys/class/net/br0/brforward")
		check(err)
		port, err := fdbPort(table, mac)
		check(err)
		fmt.Printf("CLASSIC %d sample %s %x %d\n", clock.Ticks(), read(state), mac, port)
	}
	probe := func(sec uint64, suffix byte) []byte {
		for clock.Ticks() < sec*256 {
			time.Sleep(50 * time.Millisecond)
		}
		frame := make([]byte, 60)
		copy(frame, []byte{255, 255, 255, 255, 255, 255, 2, 0, 0, 0, 1, suffix, 0x88, 0xb5})
		check(syscall.Sendto(fd, frame, 0, &syscall.SockaddrLinklayer{Ifindex: index, Protocol: ethAll, Halen: 6, Addr: [8]byte{255, 255, 255, 255, 255, 255}}))
		var buf [2048]byte
		end := time.Now().Add(2 * time.Second)
		for time.Now().Before(end) {
			n, from, err := syscall.Recvfrom(ingress, buf[:], 0)
			if err == syscall.EINTR || err == syscall.EAGAIN {
				continue
			}
			check(err)
			addr, ok := from.(*syscall.SockaddrLinklayer)
			if ok && addr.Pkttype != syscall.PACKET_OUTGOING && bytes.Equal(buf[:n], frame) {
				mac := buf[6:12]
				fmt.Printf("CLASSIC %d source %x\n", clock.Ticks(), mac)
				time.Sleep(100 * time.Millisecond)
				sample(mac)
				return mac
			}
		}
		panic("missing probe on tap0")
	}
	probe(2, 1)
	probe(17, 2)
	last := probe(32, 3)
	run("ip", "link", "set", "dev", "tap0", "down")
	fmt.Printf("CLASSIC %d down\n", clock.Ticks())
	sample(last)
}

func experiment() {
	lines := strings.Fields(read("/offers"))
	if len(lines) != 2 {
		panic("expected two BPDU payloads")
	}
	inferior, superior := offer(lines[0]), offer(lines[1])
	if be.Uint64(inferior[5:]) <= localID || be.Uint64(superior[5:]) >= localID {
		panic("offers must bracket the Linux bridge ID")
	}
	for _, fs := range []string{"proc", "sysfs"} {
		path := "/proc"
		if fs == "sysfs" {
			path = "/sys"
		}
		check(syscall.Mount(fs, path, fs, 0, ""))
	}
	fmt.Println("LINUX_KERNEL=" + read("/proc/sys/kernel/osrelease"))
	modules, err := os.ReadDir("/modules")
	check(err)
	for _, m := range modules {
		run("insmod", "/modules/"+m.Name())
	}
	run("ip", "link", "add", "name", "br0", "type", "bridge", "stp_state", "1")
	run("ip", "link", "add", "name", "tap0", "type", "veth", "peer", "name", "peer0")
	run("ip", "link", "set", "dev", "tap0", "address", "02:00:00:00:00:02")
	run("ip", "link", "set", "dev", "tap0", "master", "br0")
	run("ip", "link", "set", "dev", "tap0", "type", "bridge_slave", "cost", "4")
	run("ip", "link", "set", "dev", "peer0", "up")
	run("ip", "link", "set", "dev", "tap0", "up")
	index, err := strconv.Atoi(read("/sys/class/net/peer0/ifindex"))
	check(err)
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, ethAll)
	check(err)
	defer syscall.Close(fd)
	check(syscall.Bind(fd, &syscall.SockaddrLinklayer{Ifindex: index, Protocol: ethAll}))
	check(syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &syscall.Timeval{Usec: 200000}))
	run("ip", "link", "set", "dev", "br0", "up")
	if read("/sys/class/net/br0/bridge/stp_state") != "1" {
		panic("kernel STP is not active")
	}
	fmt.Printf("LINUX_BPDU=%x\n", capture(fd))
	ingress := openPacket("tap0")
	var buf strings.Builder
	fmt.Fprintf(&buf, "STP1 %016x 8001/4\n", uint64(localID))
	trace := observe.TraceRecorder{Clock: observe.StartClock(), W: &buf}
	inject(fd, index, inferior)
	check(trace.Capture(tap(ingress), 0x8001, 0))
	capture(fd) // observe a subsequent local-root advertisement
	expectRoot(trace, localID, "0", "0")
	inject(fd, index, superior)
	check(trace.Capture(tap(ingress), 0x8001, 0))
	expectRoot(trace, be.Uint64(superior[5:]), "1", "4")
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		fmt.Println("SHADOW", line)
	}
	check(syscall.Close(ingress))
	observeData(fd, index)
	observePair(superior)
}

func main() {
	if os.Getpid() != 1 {
		fmt.Fprintln(os.Stderr, "run only through guest/run.sh")
		os.Exit(2)
	}
	defer func() {
		if err := recover(); err != nil {
			fmt.Printf("LINUX_STP_ERROR=%v\n", err)
		}
		_ = syscall.Reboot(syscall.LINUX_REBOOT_CMD_POWER_OFF)
	}()
	check(syscall.Mount("devtmpfs", "/dev", "devtmpfs", 0, ""))
	console, err := os.OpenFile("/dev/console", os.O_RDWR, 0)
	check(err)
	os.Stdout, os.Stderr = console, console
	experiment()
	fmt.Println("LINUX_STP_OK")
}
