// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"testing"
	"time"
)

func TestReadMediaFrame(t *testing.T) {
	payload := []byte{0, 0, 0, 1, 0x65, 1, 2, 3}
	header := make([]byte, frameHeaderSize)
	copy(header, "OKVF")
	header[4] = 1
	header[5] = 1
	binary.BigEndian.PutUint32(header[24:28], 16667)
	binary.BigEndian.PutUint16(header[28:30], 1920)
	binary.BigEndian.PutUint16(header[30:32], 1080)
	binary.BigEndian.PutUint32(header[32:36], uint32(len(payload)))
	frame, err := readMediaFrame(bufio.NewReader(bytes.NewReader(append(header, payload...))))
	if err != nil {
		t.Fatal(err)
	}
	if frame.Width != 1920 || frame.Height != 1080 || frame.Duration != 16667*time.Microsecond || !bytes.Equal(frame.Payload, payload) {
		t.Fatalf("unexpected frame %#v", frame)
	}
}
