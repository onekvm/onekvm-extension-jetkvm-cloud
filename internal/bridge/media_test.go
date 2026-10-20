// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadMediaFrame(t *testing.T) {
	payload := []byte{0, 0, 0, 1, 0x65, 1, 2, 3}
	header := make([]byte, frameHeaderSize)
	copy(header, "OKVF")
	header[4] = 1
	header[5] = 1
	header[6] = 1
	binary.BigEndian.PutUint64(header[8:16], 7)
	binary.BigEndian.PutUint32(header[24:28], 16667)
	binary.BigEndian.PutUint16(header[28:30], 1920)
	binary.BigEndian.PutUint16(header[30:32], 1080)
	binary.BigEndian.PutUint32(header[32:36], uint32(len(payload)))
	frame, err := readMediaFrame(bufio.NewReader(bytes.NewReader(append(header, payload...))))
	if err != nil {
		t.Fatal(err)
	}
	if frame.Sequence != 7 || !frame.Keyframe || frame.Width != 1920 || frame.Height != 1080 || frame.Duration != 16667*time.Microsecond || !bytes.Equal(frame.Payload, payload) {
		t.Fatalf("unexpected frame %#v", frame)
	}
}

func TestSharedMediaRingReturnsOldestFrameAndReleasesSlot(t *testing.T) {
	t.Parallel()
	const (
		slotCount    = 2
		slotCapacity = 128
		stride       = sharedRingSlotHeader + slotCapacity
	)
	ring := &sharedMediaRing{
		memoryFD: -1, eventFD: -1,
		memory:    make([]byte, sharedRingHeaderSize+slotCount*stride),
		slotCount: slotCount, slotCapacity: slotCapacity, stride: stride,
	}
	writeSlot := func(index int, sequence uint64, payload []byte) {
		offset := sharedRingHeaderSize + index*stride
		binary.LittleEndian.PutUint32(ring.memory[offset+4:offset+8], uint32(len(payload)))
		binary.LittleEndian.PutUint64(ring.memory[offset+8:offset+16], sequence)
		binary.LittleEndian.PutUint32(ring.memory[offset+24:offset+28], 16667)
		binary.LittleEndian.PutUint16(ring.memory[offset+28:offset+30], 1920)
		binary.LittleEndian.PutUint16(ring.memory[offset+30:offset+32], 1080)
		ring.memory[offset+32] = 1
		ring.memory[offset+33] = 1
		copy(ring.memory[offset+sharedRingSlotHeader:], payload)
		atomic.StoreUint32(ring.uint32At(offset), sharedRingStateReady)
	}
	writeSlot(0, 2, []byte("second"))
	writeSlot(1, 1, []byte("first"))

	frame, available, err := ring.takeNextFrame()
	if err != nil {
		t.Fatal(err)
	}
	if !available || frame.Sequence != 1 || !frame.Keyframe || string(frame.Payload) != "first" {
		t.Fatalf("unexpected shared-ring frame: available=%t frame=%#v", available, frame)
	}
	offset := sharedRingHeaderSize + stride
	if state := atomic.LoadUint32(ring.uint32At(offset)); state != sharedRingStateReading {
		t.Fatalf("leased slot state = %d", state)
	}
	frame.Release()
	if state := atomic.LoadUint32(ring.uint32At(offset)); state != sharedRingStateFree {
		t.Fatalf("released slot state = %d", state)
	}
}
