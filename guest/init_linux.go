// SPDX-License-Identifier: Apache-2.0
//go:build linux && amd64

// PID 1 in a disposable, NIC-less guest. The only traffic is local to a veth.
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

// Listen independently on the bridge end of the veth. The test
// harness injects on peer0. The observer only receives on tap0.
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
	ingress, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, ethAll)
	check(err)
	defer syscall.Close(ingress)
	tapIndex, err := strconv.Atoi(read("/sys/class/net/tap0/ifindex"))
	check(err)
	check(syscall.Bind(ingress, &syscall.SockaddrLinklayer{Ifindex: tapIndex, Protocol: ethAll}))
	check(syscall.SetsockoptTimeval(ingress, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &syscall.Timeval{Usec: 200000}))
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
