//go:build darwin && arm64

package proxy

import (
	"testing"
	"unsafe"
)

func TestMachLayout(t *testing.T) {
	// Darwin SDK mach/message.h and mach/port.h, arm64 userspace.
	var msg machMessage
	for _, check := range []struct {
		name      string
		got, want uintptr
	}{
		{"message size", unsafe.Sizeof(msg), 48},
		{"message ID", unsafe.Offsetof(msg.id), 20},
		{"descriptor count", unsafe.Offsetof(msg.descriptorCount), 24},
		{"OOL address low", unsafe.Offsetof(msg.addressLow), 28},
		{"OOL address high", unsafe.Offsetof(msg.addressHigh), 32},
		{"OOL descriptor type", unsafe.Offsetof(msg.kind), 39},
		{"OOL size", unsafe.Offsetof(msg.dataSize), 40},
		{"Mozc byte count", unsafe.Offsetof(msg.count), 44},
		{"receive buffer size", unsafe.Sizeof(machReply{}), 56},
		{"port options size", unsafe.Sizeof(machPortOptions{}), 24},
	} {
		if check.got != check.want {
			t.Errorf("%s: got %d, want %d", check.name, check.got, check.want)
		}
	}
}
