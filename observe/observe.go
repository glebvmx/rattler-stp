// SPDX-License-Identifier: Apache-2.0

// Package observe records a bridge experiment without controlling the bridge.
// All output interfaces represent predictions. The package has no network writer.
package observe

import (
	"encoding/binary"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

type Clock interface{ Ticks() uint64 }
type Monotonic struct{ origin time.Time }

func StartClock() Monotonic       { return Monotonic{time.Now()} }
func (c Monotonic) Ticks() uint64 { return uint64(time.Since(c.origin) / (time.Second / 256)) }

type BPDUReceiver interface{ Receive() ([]byte, error) }
type BPDUTransmitter interface {
	PredictTX(t uint64, port uint16, payload []byte) error
}
type PortController interface {
	PredictPort(t uint64, port uint16, role, phase byte, learn, forward bool) error
}
type FDBController interface {
	PredictFlush(t uint64, port uint16) error
}
type Predictions interface {
	BPDUTransmitter
	PortController
	FDBController
}
type Log struct{ W io.Writer }

func (l Log) PredictTX(t uint64, p uint16, b []byte) error {
	_, err := fmt.Fprintf(l.W, "%d tx %04x %x\n", t, p, b)
	return err
}
func (l Log) PredictPort(t uint64, p uint16, r, g byte, learn, forward bool) error {
	_, err := fmt.Fprintf(l.W, "%d port %04x role=%d phase=%d learn=%t forward=%t\n", t, p, r, g, learn, forward)
	return err
}
func (l Log) PredictFlush(t uint64, p uint16) error {
	_, err := fmt.Fprintf(l.W, "%d flush %04x\n", t, p)
	return err
}

// Payload strips 802.3 and LLC headers and padding. Only the two fixed
// Configuration and rapid payload sizes of the migration experiment apply.
func Payload(frame []byte) ([]byte, error) {
	if len(frame) < 17 || string(frame[:6]) != "\x01\x80\xc2\x00\x00\x00" || string(frame[14:17]) != "BB\x03" {
		return nil, fmt.Errorf("invalid bridge envelope")
	}
	n := int(binary.BigEndian.Uint16(frame[12:])) - 3
	if (n != 35 && n != 36) || len(frame) < 17+n {
		return nil, fmt.Errorf("invalid LLC length")
	}
	b := frame[17 : 17+n]
	kind := binary.BigEndian.Uint32(b)
	if n == 35 && kind != 0 || n == 36 && (kind != 0x202 || b[35] != 0) {
		return nil, fmt.Errorf("unexpected BPDU header")
	}
	return b, nil
}

type TraceRecorder struct {
	Clock Clock
	W     io.Writer
}

func (r TraceRecorder) Capture(in BPDUReceiver, p uint16, epoch uint64) error {
	f, err := in.Receive()
	if err != nil {
		return err
	}
	data, err := Payload(f)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(r.W, "%d rx %04x %d %x\n", r.Clock.Ticks(), p, epoch, data)
	return err
}

// Linux bridge IDs use four hex priority digits followed by a dotted MAC.
func (r TraceRecorder) Election(id, port, cost string) error {
	if len(id) != 17 || id[4] != '.' {
		return fmt.Errorf("bad root ID")
	}
	root, err := strconv.ParseUint(strings.Replace(id, ".", "", 1), 16, 64)
	if err != nil {
		return err
	}
	p, err := strconv.ParseUint(port, 10, 12)
	if err != nil {
		return err
	}
	c, err := strconv.ParseUint(cost, 10, 32)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(r.W, "%d root %016x %d %d\n", r.Clock.Ticks(), root, p, c)
	return err
}
