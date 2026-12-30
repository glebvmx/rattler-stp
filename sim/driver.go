// SPDX-License-Identifier: Apache-2.0

// Package main routes STP frames between instances of the Rattler transition
// function. STP_DRIVER points to the executable supplied by the caller.
package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
)

const (
	start byte = iota
	receive
	canonicalize
	advance
	disable
	enable
	source
)

const (
	blocked byte = iota
	rootPort
	designated
)

const frameLen = 35

type bpdu [frameLen]byte

type port struct {
	id, cost uint16
	present  bool
	best     bpdu
}

type bridge struct {
	id    uint64
	ports []port
	// The following fields are observations, never inputs to Rattler.
	root   uint64
	cost   uint32
	parent uint16
	roles  []byte
}

type event struct {
	kind    byte
	now     uint64
	ingress uint16
	data    []byte
}

type action struct {
	port uint16
	data bpdu
}

var (
	invalid  = errors.New("invalid input")
	overflow = errors.New("arithmetic overflow")
)

type driver struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out io.ReadCloser
}

func openDriver() (*driver, error) {
	path := os.Getenv("STP_DRIVER")
	if path == "" {
		return nil, errors.New("set STP_DRIVER to the Rattler driver executable")
	}
	cmd := exec.Command(path)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &driver{cmd, in, out}, nil
}

func (d *driver) close() error {
	// Every complete exchange consumed exactly one reply. After the
	// request stream ends, only a clean EOF and successful exit are valid.
	inputErr := d.in.Close()
	var extra [1]byte
	n, outputErr := io.ReadFull(d.out, extra[:])
	if n != 0 {
		outputErr = errors.New("trailing driver data")
	} else if outputErr == io.EOF {
		outputErr = nil
	}
	// Stop reading at the first extra byte, and always reap the process.
	closeErr := d.out.Close()
	waitErr := d.cmd.Wait()
	return errors.Join(inputErr, outputErr, closeErr, waitErr)
}

var be = binary.BigEndian

func (b bridge) appendState(buf []byte) []byte {
	buf = be.AppendUint64(buf, b.id)
	buf = append(buf, byte(len(b.ports)))
	for _, p := range b.ports {
		buf = be.AppendUint16(buf, p.id)
		buf = be.AppendUint16(buf, p.cost)
		var present byte
		if p.present {
			present = 1
		}
		buf = append(buf, present)
		buf = append(buf, p.best[:]...)
	}
	return buf
}

// A single process handles all calls. Each request carries the entire input
// state so different schedules can share the process without sharing state.
func (d *driver) call(b bridge, e event) ([]byte, error) {
	const fixed = 9 + 13 // State header plus event header
	if len(b.ports) > 255 || len(e.data) > 65535-fixed-40*len(b.ports) {
		return nil, errors.New("request exceeds wire format limits")
	}
	buf := b.appendState(make([]byte, 4, 4+fixed+40*len(b.ports)+len(e.data)))
	return d.exchange(buf, e, 0)
}

func (d *driver) exchange(buf []byte, e event, mode uint32) ([]byte, error) {
	buf = append(buf, e.kind)
	buf = be.AppendUint64(buf, e.now)
	buf = be.AppendUint16(buf, e.ingress)
	buf = be.AppendUint16(buf, uint16(len(e.data)))
	buf = append(buf, e.data...)
	be.PutUint32(buf, uint32(len(buf)-4)|mode)
	if _, err := d.in.Write(buf); err != nil {
		return nil, fmt.Errorf("write request: %w", err)
	}
	if _, err := io.ReadFull(d.out, buf[:4]); err != nil {
		return nil, fmt.Errorf("read response length: %w", err)
	}
	n := be.Uint32(buf)
	if n < 1 || n > 65535 {
		return nil, fmt.Errorf("unexpected response size %d", n)
	}
	raw := make([]byte, n)
	if _, err := io.ReadFull(d.out, raw); err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	switch {
	case raw[0] == 0:
		return raw[1:], nil
	case n == 1 && raw[0] == 1:
		return nil, invalid
	case n == 1 && raw[0] == 2:
		return nil, overflow
	default:
		return nil, fmt.Errorf("unexpected status %d with size %d", raw[0], n)
	}
}

func (d *driver) step(b bridge, e event) (bridge, []action, error) {
	raw, err := d.call(b, e)
	if err != nil {
		return b, nil, err
	}
	next, tx, err := parseStep(b, raw)
	if err != nil {
		return b, nil, err
	}
	return next, tx, nil
}

func parseStep(b bridge, raw []byte) (bridge, []action, error) {
	next, raw, err := parseState(b, raw)
	if err != nil {
		return b, nil, err
	}
	return parseActions(next, raw)
}

func parseState(b bridge, raw []byte) (bridge, []byte, error) {
	n := len(b.ports)
	if len(raw) < 9+40*n || be.Uint64(raw) != b.id || int(raw[8]) != n {
		return b, nil, errors.New("short response or changed bridge configuration")
	}
	raw = raw[9:]
	next := bridge{id: b.id, ports: make([]port, n)}
	for i, p := range b.ports {
		if be.Uint16(raw) != p.id || be.Uint16(raw[2:]) != p.cost || raw[4] > 1 {
			return b, nil, fmt.Errorf("invalid state for port %04x", p.id)
		}
		p.present = raw[4] == 1
		copy(p.best[:], raw[5:40])
		if !p.present && p.best != (bpdu{}) {
			return b, nil, fmt.Errorf("nonempty absent record on %04x", p.id)
		}
		next.ports[i] = p
		raw = raw[40:]
	}
	return next, raw, nil
}

func parseActions(next bridge, raw []byte) (bridge, []action, error) {
	n := len(next.ports)
	if len(raw) < 14+n+1 {
		return next, nil, errors.New("short response actions")
	}
	next.root = be.Uint64(raw)
	next.cost = be.Uint32(raw[8:])
	next.parent = be.Uint16(raw[12:])
	next.roles = bytes.Clone(raw[14 : 14+n])
	count := int(raw[14+n])
	raw = raw[15+n:]
	if len(raw) != count*(2+frameLen) {
		return next, nil, errors.New("invalid transmission count")
	}
	tx := make([]action, count)
	for i := range tx {
		tx[i].port = be.Uint16(raw)
		copy(tx[i].data[:], raw[2:])
		raw = raw[2+frameLen:]
	}
	return next, tx, nil
}
