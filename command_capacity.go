package appdgo

import (
	"appdgo/internal/hass"
	"errors"
	"time"
)

const serviceCommandReserve = 64

// CommandLimits are bootstrap settings. They apply across execution epochs;
// obsolete queued jobs retain their budget until the transport releases them.
type CommandLimits struct {
	MaxOutstanding  int
	MaxPayloadBytes int
}

func DefaultCommandLimits() CommandLimits {
	return CommandLimits{MaxOutstanding: 1024, MaxPayloadBytes: 16 << 20}
}

// NewWithCommandLimits configures admission before any worker is started.
func NewWithCommandLimits(path string, limits CommandLimits) (*Runtime, error) {
	if limits.MaxOutstanding < 1 || limits.MaxOutstanding > 16384 || limits.MaxPayloadBytes < maxSDKPayload || limits.MaxPayloadBytes > 1<<30 {
		return nil, errors.New("command limits require 1..16384 commands and 64 KiB..1 GiB payload capacity")
	}
	r, err := New(path)
	if err != nil {
		return nil, err
	}
	r.commandLimits = limits
	r.resizeCommandChannels()
	return r, nil
}

func (r *Runtime) resizeCommandChannels() {
	r.stateWriteJobs = make(chan hass.StateWriteJob, r.commandLimits.MaxOutstanding)
	r.stateWriteResults = make(chan hass.StateWriteResult, r.commandLimits.MaxOutstanding)
	r.notifyJobs = make(chan notificationJob, r.commandLimits.MaxOutstanding)
	// MQTT and Frigate each have one probe slot. Service jobs can also occupy
	// the worker's active slot. Frigate jobs can emit one extra diagnostic.
	const probeSlots = 2
	serviceSlots := cap(r.serviceNotifyJobs) + 1
	frigateDiagnostics := cap(r.frigateJobs) + frigateNotificationWorkers
	r.mailbox = make(chan func(), probeSlots+r.commandLimits.MaxOutstanding+serviceSlots+frigateDiagnostics)
}

type commandLease struct {
	epoch              uint64
	session            uint64
	bytes              int
	released, terminal bool
}

func (r *Runtime) commandBytes() int {
	n := 0
	for _, lease := range r.commandLeases {
		if !lease.released {
			n += lease.bytes
		}
	}
	return n
}

func (r *Runtime) newExecutionOperation(kind string) (string, error) {
	id, err := r.allocateOperation(kind, 2*r.commandLimits.MaxOutstanding)
	if err == nil {
		op := r.operations[id]
		op.Epoch = r.epoch
		r.operations[id] = op
	}
	return id, err
}

func (r *Runtime) reserveCommand(id string, bytes int) error {
	if len(r.commandLeases) >= r.commandLimits.MaxOutstanding || r.commandBytes()+bytes > r.commandLimits.MaxPayloadBytes {
		r.status.CommandsRejected++
		return ErrBusy
	}
	r.commandLeases[id] = &commandLease{epoch: r.epoch, bytes: bytes}
	op := r.operations[id]
	op.Epoch = r.epoch
	r.operations[id] = op
	return nil
}

func (r *Runtime) releaseCommandTransport(id string) {
	lease := r.commandLeases[id]
	if lease == nil {
		return
	}
	lease.released = true
	if lease.terminal {
		delete(r.commandLeases, id)
	}
}

func (r *Runtime) terminalCommand(id string) {
	lease := r.commandLeases[id]
	if lease == nil {
		return
	}
	lease.terminal = true
	if lease.released {
		delete(r.commandLeases, id)
	}
}

func (r *Runtime) rollbackCommand(id string) {
	delete(r.commandLeases, id)
	delete(r.operations, id)
	// Admission is serialized in G1 and only the just-created record is removed.
	if len(r.opOrder) > 0 && r.opOrder[len(r.opOrder)-1] == id {
		r.opOrder = r.opOrder[:len(r.opOrder)-1]
	}
}

func (r *Runtime) oldestCommandAge() time.Duration {
	var age time.Duration
	for id := range r.commandLeases {
		if op, ok := r.operations[id]; ok {
			age = max(age, r.now().Sub(op.CreatedAt))
		}
	}
	return age
}
