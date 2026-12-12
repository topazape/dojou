//go:build darwin && arm64

package mozc

import (
	"context"
	"fmt"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// MaxPayload is the maximum size of a Mozc request or reply.
const MaxPayload = 16 << 20

const (
	mozcService         = "org.mozc.inputmethod.Japanese.Converter.session"
	mozcProtocolVersion = 3

	machComplex       = 0x80000000
	machCopySend      = 19
	machMakeSend      = 20
	machVirtualCopy   = 1
	machOOLDescriptor = 1
	machSend          = 0x01
	machReceive       = 0x02
	machSendTimeout   = 0x10
	machRecvTimeout   = 0x100
	machSendTimedOut  = 0x10000004
	machRecvTimedOut  = 0x10004003
)

// The SDK packs the 64-bit OOL address at offset 28. Two uint32 words
// preserve its four-byte alignment in Go on little-endian Darwin/arm64.
type machMessage struct {
	bits, size, remote, local, voucher uint32
	id                                 int32
	descriptorCount                    uint32
	addressLow, addressHigh            uint32
	deallocate, copy, pad, kind        uint8
	dataSize, count                    uint32
}

type machReply struct {
	message machMessage
	trailer [2]uint32
}

type machPortOptions struct {
	flags, queueLimit uint32
	reserved          [2]uint64
}

type machAPI struct {
	task, bootstrap *uint32
	lookup          func(uint32, string, *uint32) int32
	construct       func(uint32, *machPortOptions, uint64, *uint32) int32
	destruct        func(uint32, uint32, int32, uint64) int32
	deallocate      func(uint32, uint32) int32
	message         func(*machMessage, uint32, uint32, uint32, uint32, uint32, uint32) int32
	destroyMessage  func(*machMessage)
	malloc          func(uintptr) unsafe.Pointer
	free            func(unsafe.Pointer)
	copyFromAddress func(unsafe.Pointer, uintptr, uintptr) unsafe.Pointer
}

var loadMach = sync.OnceValues(func() (*machAPI, error) {
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	api := new(machAPI)
	for _, symbol := range []struct {
		name string
		dest any
	}{
		{"mach_task_self_", &api.task}, {"bootstrap_port", &api.bootstrap},
		{"bootstrap_look_up", &api.lookup}, {"mach_port_construct", &api.construct},
		{"mach_port_destruct", &api.destruct}, {"mach_port_deallocate", &api.deallocate},
		{"mach_msg", &api.message}, {"mach_msg_destroy", &api.destroyMessage},
		{"malloc", &api.malloc}, {"free", &api.free}, {"memcpy", &api.copyFromAddress},
	} {
		address, err := purego.Dlsym(lib, symbol.name)
		if err != nil {
			_ = purego.Dlclose(lib)
			return nil, fmt.Errorf("load %s: %w", symbol.name, err)
		}
		switch dest := symbol.dest.(type) {
		case **uint32:
			// Dlsym returns the address of each Mach port global.
			*dest = *(**uint32)(unsafe.Pointer(&address))
		default:
			purego.RegisterFunc(dest, address)
		}
	}
	return api, nil
})

// Call exchanges serialized Mozc commands over Mach IPC.
func Call(ctx context.Context, input []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	if len(input) > MaxPayload {
		return nil, status.Error(codes.ResourceExhausted, "Mozc request exceeds size limit")
	}
	api, err := loadMach()
	if err != nil {
		return nil, status.Error(codes.Internal, "could not load Mach IPC")
	}
	task := *api.task
	var server uint32
	if api.lookup(*api.bootstrap, mozcService, &server) != 0 {
		return nil, status.Error(codes.Unavailable, "Mozc Mach service unavailable")
	}
	defer api.deallocate(task, server)

	var reply uint32
	if api.construct(task, &machPortOptions{}, 0, &reply) != 0 {
		return nil, status.Error(codes.Internal, "could not allocate Mach reply port")
	}
	defer api.destruct(task, reply, 0, 0)

	payload := api.malloc(uintptr(len(input)))
	if payload == nil {
		return nil, status.Error(codes.Internal, "could not allocate Mach payload")
	}
	defer api.free(payload)
	copy(unsafe.Slice((*byte)(payload), len(input)), input)

	address := uintptr(payload)
	request := machMessage{
		bits: machComplex | machCopySend | (machMakeSend << 8),
		size: uint32(unsafe.Sizeof(machMessage{})), remote: server, local: reply,
		id: mozcProtocolVersion, descriptorCount: 1,
		addressLow: uint32(address), addressHigh: uint32(address >> 32),
		copy: machVirtualCopy, kind: machOOLDescriptor,
		dataSize: uint32(len(input)), count: uint32(len(input)),
	}
	timeout, err := machTimeout(ctx)
	if err != nil {
		return nil, err
	}
	switch api.message(&request, machSend|machSendTimeout, request.size, 0, 0, timeout, 0) {
	case 0:
	case machSendTimedOut:
		return nil, status.Error(codes.DeadlineExceeded, "Mozc IPC timed out")
	default:
		return nil, status.Error(codes.Unavailable, "Mozc Mach service unavailable")
	}

	timeout, err = machTimeout(ctx)
	if err != nil {
		return nil, err
	}
	var response machReply
	message := &response.message
	switch api.message(message, machReceive|machRecvTimeout, 0, uint32(unsafe.Sizeof(response)), reply, timeout, 0) {
	case 0:
		defer api.destroyMessage(message)
	case machRecvTimedOut:
		return nil, status.Error(codes.DeadlineExceeded, "Mozc IPC timed out")
	default:
		return nil, status.Error(codes.DataLoss, "invalid Mozc IPC reply")
	}
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	address = uintptr(message.addressHigh)<<32 | uintptr(message.addressLow)
	if message.id != mozcProtocolVersion || message.size != uint32(unsafe.Sizeof(*message)) ||
		message.bits&machComplex == 0 || message.descriptorCount != 1 ||
		message.kind != machOOLDescriptor || message.count != message.dataSize ||
		(message.dataSize != 0 && address == 0) {
		return nil, status.Error(codes.DataLoss, "invalid Mozc IPC reply")
	}
	if message.dataSize > MaxPayload {
		return nil, status.Error(codes.ResourceExhausted, "Mozc reply exceeds size limit")
	}
	output := make([]byte, message.dataSize)
	if len(output) != 0 {
		api.copyFromAddress(unsafe.Pointer(&output[0]), address, uintptr(len(output)))
	}
	return output, nil
}

func machTimeout(ctx context.Context) (uint32, error) {
	if err := ctx.Err(); err != nil {
		return 0, status.FromContextError(err).Err()
	}
	deadline, _ := ctx.Deadline()
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return 0, status.Error(codes.DeadlineExceeded, "Mozc IPC timed out")
	}
	return uint32((remaining + time.Millisecond - 1) / time.Millisecond), nil
}
