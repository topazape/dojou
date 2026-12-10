//go:build darwin && cgo

package main

/*
#include <mach/mach.h>
#include <servers/bootstrap.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

typedef struct {
	mach_msg_header_t header;
	mach_msg_body_t body;
	mach_msg_ool_descriptor_t data;
	mach_msg_type_number_t count;
} mozc_message;

enum {
	MOZC_OK,
	MOZC_UNAVAILABLE,
	MOZC_TIMEOUT,
	MOZC_BAD_REPLY,
	MOZC_TOO_LARGE,
	MOZC_INTERNAL
};

static int call_mozc(const void *input, uint32_t size, uint32_t timeout,
	uint32_t limit, void **output, uint32_t *output_size) {
	const mach_msg_id_t protocol_version = 3;
	mach_port_t task = mach_task_self();
	mach_port_t server = MACH_PORT_NULL;
	mach_port_t reply = MACH_PORT_NULL;
	int result = MOZC_INTERNAL;
	uint64_t deadline = clock_gettime_nsec_np(CLOCK_UPTIME_RAW) + (uint64_t)timeout * 1000000;

	if (bootstrap_look_up(bootstrap_port,
	    "org.mozc.inputmethod.Japanese.Converter.session", &server) != KERN_SUCCESS) {
		return MOZC_UNAVAILABLE;
	}
	if (mach_port_construct(task, &(mach_port_options_t){0}, 0, &reply) != KERN_SUCCESS) {
		goto done;
	}

	mozc_message request = {0};
	request.header.msgh_bits = MACH_MSGH_BITS(MACH_MSG_TYPE_COPY_SEND, MACH_MSG_TYPE_MAKE_SEND)
	    | MACH_MSGH_BITS_COMPLEX;
	request.header.msgh_size = sizeof(request);
	request.header.msgh_remote_port = server;
	request.header.msgh_local_port = reply;
	request.header.msgh_id = protocol_version;
	request.body.msgh_descriptor_count = 1;
	request.data.address = (void *)input;
	request.data.size = size;
	request.data.copy = MACH_MSG_VIRTUAL_COPY;
	request.data.type = MACH_MSG_OOL_DESCRIPTOR;
	request.count = size;

	uint64_t now = clock_gettime_nsec_np(CLOCK_UPTIME_RAW);
	if (now >= deadline) {
		result = MOZC_TIMEOUT;
		goto done;
	}
	kern_return_t kr = mach_msg(&request.header, MACH_SEND_MSG | MACH_SEND_TIMEOUT,
	    sizeof(request), 0, MACH_PORT_NULL, (deadline - now + 999999) / 1000000, MACH_PORT_NULL);
	if (kr != MACH_MSG_SUCCESS) {
		result = kr == MACH_SEND_TIMED_OUT ? MOZC_TIMEOUT : MOZC_UNAVAILABLE;
		goto done;
	}

	struct {
		mozc_message message;
		mach_msg_trailer_t trailer;
	} response = {0};
	now = clock_gettime_nsec_np(CLOCK_UPTIME_RAW);
	if (now >= deadline) {
		result = MOZC_TIMEOUT;
		goto done;
	}
	kr = mach_msg(&response.message.header, MACH_RCV_MSG | MACH_RCV_TIMEOUT,
	    0, sizeof(response), reply, (deadline - now + 999999) / 1000000, MACH_PORT_NULL);
	if (kr != MACH_MSG_SUCCESS) {
		result = kr == MACH_RCV_TIMED_OUT ? MOZC_TIMEOUT : MOZC_BAD_REPLY;
		goto done;
	}

	mozc_message *message = &response.message;
	if (message->header.msgh_id != protocol_version ||
	    message->header.msgh_size != sizeof(*message) ||
	    !(message->header.msgh_bits & MACH_MSGH_BITS_COMPLEX) ||
	    message->body.msgh_descriptor_count != 1 ||
	    message->data.type != MACH_MSG_OOL_DESCRIPTOR ||
	    message->count != message->data.size ||
	    (message->data.size != 0 && message->data.address == NULL)) {
		result = MOZC_BAD_REPLY;
	} else if (message->data.size > limit) {
		result = MOZC_TOO_LARGE;
	} else if (message->data.size == 0) {
		result = MOZC_OK;
	} else {
		*output = malloc(message->data.size);
		if (*output != NULL) {
			memcpy(*output, message->data.address, message->data.size);
			*output_size = message->data.size;
			result = MOZC_OK;
		}
	}
	mach_msg_destroy(&message->header);

done:
	if (reply != MACH_PORT_NULL) {
		mach_port_destruct(task, reply, 0, 0);
	}
	mach_port_deallocate(task, server);
	return result;
}
*/
import "C"

import (
	"context"
	"time"
	"unsafe"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func mozcCall(ctx context.Context, input []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	deadline, _ := ctx.Deadline()
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return nil, status.Error(codes.DeadlineExceeded, "Mozc IPC timed out")
	}
	// Use C-owned memory for the Mach out-of-line descriptor.
	payload := C.CBytes(input)
	defer C.free(payload)
	var output unsafe.Pointer
	var size C.uint32_t
	result := C.call_mozc(payload, C.uint32_t(len(input)),
		C.uint32_t((remaining+time.Millisecond-1)/time.Millisecond), maxPayload, &output, &size)
	defer C.free(output)
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	switch result {
	case C.MOZC_OK:
		return C.GoBytes(output, C.int(size)), nil
	case C.MOZC_UNAVAILABLE:
		return nil, status.Error(codes.Unavailable, "Mozc Mach service unavailable")
	case C.MOZC_TIMEOUT:
		return nil, status.Error(codes.DeadlineExceeded, "Mozc IPC timed out")
	case C.MOZC_BAD_REPLY:
		return nil, status.Error(codes.DataLoss, "invalid Mozc IPC reply")
	case C.MOZC_TOO_LARGE:
		return nil, status.Error(codes.ResourceExhausted, "Mozc reply exceeds size limit")
	default:
		return nil, status.Error(codes.Internal, "Mozc IPC failed")
	}
}
