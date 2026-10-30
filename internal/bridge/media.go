// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	defaultMediaSocket     = "/run/onekvm/extension-media.sock"
	frameHeaderSize        = 40
	maxFrameBytes          = 8 << 20
	sharedRingTransport    = "shm-ring-v1"
	sharedRingMarker       = byte('R')
	sharedRingHeaderSize   = 64
	sharedRingSlotHeader   = 64
	sharedRingStateFree    = uint32(0)
	sharedRingStateReady   = uint32(2)
	sharedRingStateReading = uint32(3)
)

type mediaFrame struct {
	Sequence uint64
	Duration time.Duration
	Width    uint16
	Height   uint16
	Keyframe bool
	Codec    byte
	Payload  []byte
	release  func()
}

func (f *mediaFrame) Release() {
	if f.release != nil {
		f.release()
		f.release = nil
	}
}

type sharedMediaRing struct {
	memoryFD     int
	eventFD      int
	memory       []byte
	slotCount    int
	slotCapacity int
	stride       int
	closeOnce    sync.Once
}

type mediaStream struct {
	connection         *net.UnixConn
	connectionFD       int
	legacyReader       *bufio.Reader
	ring               *sharedMediaRing
	videoCodec         byte
	lastSequence       uint64
	waitingForKeyframe bool
	closeOnce          sync.Once
}

func readExtensionToken() (string, error) {
	directory := os.Getenv("CREDENTIALS_DIRECTORY")
	if directory == "" {
		return "", errors.New("CREDENTIALS_DIRECTORY is not set")
	}
	data, err := os.ReadFile(filepath.Join(directory, "onekvm-token"))
	if err != nil {
		return "", fmt.Errorf("read OneKVM extension token: %w", err)
	}
	token := strings.TrimSpace(string(data))
	if token == "" || len(token) > 4096 {
		return "", errors.New("OneKVM extension token is invalid")
	}
	return token, nil
}

func openMedia(extensionID, codec string) (*mediaStream, error) {
	token, err := readExtensionToken()
	if err != nil {
		return nil, err
	}
	videoCodec := byte(1)
	if codec == "h265" {
		videoCodec = 2
	}
	stream, ringErr := openMediaTransport(extensionID, token, codec, true)
	if ringErr == nil {
		stream.videoCodec = videoCodec
		return stream, nil
	}
	stream, err = openMediaTransport(extensionID, token, codec, false)
	if err != nil {
		return nil, fmt.Errorf("connect to OneKVM media: %w", err)
	}
	stream.videoCodec = videoCodec
	return stream, nil
}

func probeVideoCodec(extensionID string) (string, error) {
	token, err := readExtensionToken()
	if err != nil {
		return "", err
	}
	address := &net.UnixAddr{Name: defaultMediaSocket, Net: "unix"}
	connection, err := net.DialUnix("unix", nil, address)
	if err != nil {
		return "", fmt.Errorf("connect to OneKVM media socket: %w", err)
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(3 * time.Second))
	encoded, err := json.Marshal(struct {
		Version         int    `json:"version"`
		ExtensionID     string `json:"extension_id"`
		Token           string `json:"token"`
		Video           string `json:"video"`
		ClientTransport string `json:"client_transport"`
	}{
		Version: 1, ExtensionID: extensionID, Token: token, Video: "info",
		ClientTransport: "jetkvm-cloud",
	})
	if err != nil {
		return "", err
	}
	if _, err := connection.Write(append(encoded, '\n')); err != nil {
		return "", fmt.Errorf("request OneKVM media info: %w", err)
	}
	var header [frameHeaderSize]byte
	if _, err := io.ReadFull(connection, header[:]); err != nil {
		return "", fmt.Errorf("read OneKVM media info: %w", err)
	}
	if string(header[:4]) != "OKVF" || header[4] != 1 {
		return "", errors.New("invalid OneKVM media info")
	}
	switch header[5] {
	case 1:
		return "h264", nil
	case 2:
		return "h265", nil
	default:
		return "", fmt.Errorf("unsupported OneKVM video codec %d", header[5])
	}
}

func openMediaTransport(extensionID, token, codec string, sharedRing bool) (*mediaStream, error) {
	address := &net.UnixAddr{Name: defaultMediaSocket, Net: "unix"}
	connection, err := net.DialUnix("unix", nil, address)
	if err != nil {
		return nil, fmt.Errorf("connect to OneKVM media socket: %w", err)
	}
	_ = connection.SetDeadline(time.Now().Add(3 * time.Second))
	subscription := struct {
		Version         int    `json:"version"`
		ExtensionID     string `json:"extension_id"`
		Token           string `json:"token"`
		Video           string `json:"video"`
		Codec           string `json:"codec"`
		FPS             int    `json:"fps"`
		Transport       string `json:"transport,omitempty"`
		ClientTransport string `json:"client_transport"`
	}{
		Version: 1, ExtensionID: extensionID, Token: token, Video: "encoded",
		Codec: codec, FPS: 60, ClientTransport: "jetkvm-cloud",
	}
	if sharedRing {
		subscription.Transport = sharedRingTransport
	}
	encoded, err := json.Marshal(subscription)
	if err != nil {
		connection.Close()
		return nil, err
	}
	encoded = append(encoded, '\n')
	if _, err := connection.Write(encoded); err != nil {
		connection.Close()
		return nil, fmt.Errorf("subscribe to OneKVM media: %w", err)
	}
	stream := &mediaStream{connection: connection, connectionFD: -1, waitingForKeyframe: true}
	if err := stream.captureConnectionFD(); err != nil {
		connection.Close()
		return nil, err
	}
	if sharedRing {
		ring, prefix, err := receiveSharedMediaRing(connection)
		if err != nil {
			connection.Close()
			return nil, err
		}
		stream.ring = ring
		if ring == nil {
			stream.legacyReader = bufio.NewReaderSize(io.MultiReader(bytes.NewReader([]byte{prefix}), connection), 256<<10)
		}
	} else {
		stream.legacyReader = bufio.NewReaderSize(connection, 256<<10)
	}
	_ = connection.SetDeadline(time.Time{})
	_ = stream.requestKeyframe()
	return stream, nil
}

func (s *mediaStream) captureConnectionFD() error {
	raw, err := s.connection.SyscallConn()
	if err != nil {
		return err
	}
	var descriptor int
	if err := raw.Control(func(fd uintptr) { descriptor = int(fd) }); err != nil {
		return err
	}
	s.connectionFD = descriptor
	return nil
}

func (s *mediaStream) requestKeyframe() error {
	_, err := io.WriteString(s.connection, "{\"request\":\"keyframe\"}\n")
	return err
}

func (s *mediaStream) Transport() string {
	if s.ring != nil {
		return sharedRingTransport
	}
	return "stream-v1"
}

func (s *mediaStream) ReadFrame() (mediaFrame, error) {
	for {
		var frame mediaFrame
		var err error
		if s.ring != nil {
			for {
				var available bool
				frame, available, err = s.ring.takeNextFrame(s.videoCodec)
				if err != nil || available {
					break
				}
				if err = s.waitForRing(); err != nil {
					break
				}
			}
		} else {
			frame, err = readMediaFrame(s.legacyReader)
		}
		if err != nil {
			return mediaFrame{}, err
		}
		if frame.Codec != s.videoCodec {
			frame.Release()
			return mediaFrame{}, fmt.Errorf("unexpected media codec %d", frame.Codec)
		}
		if s.lastSequence != 0 && frame.Sequence != s.lastSequence+1 {
			if !s.waitingForKeyframe {
				s.waitingForKeyframe = true
				_ = s.requestKeyframe()
			}
		}
		s.lastSequence = frame.Sequence
		if s.waitingForKeyframe {
			if !frame.Keyframe {
				frame.Release()
				continue
			}
			s.waitingForKeyframe = false
		}
		return frame, nil
	}
}

func (s *mediaStream) waitForRing() error {
	poll := []unix.PollFd{
		{Fd: int32(s.ring.eventFD), Events: unix.POLLIN},
		{Fd: int32(s.connectionFD), Events: unix.POLLIN | unix.POLLHUP | unix.POLLERR},
	}
	for {
		ready, err := unix.Poll(poll, 1000)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		if ready == 0 {
			continue
		}
		if poll[1].Revents != 0 {
			return io.EOF
		}
		if poll[0].Revents&unix.POLLIN != 0 {
			var counter [8]byte
			n, err := unix.Read(s.ring.eventFD, counter[:])
			if err != nil && !errors.Is(err, unix.EAGAIN) {
				return err
			}
			if err == nil && n != len(counter) {
				return io.ErrUnexpectedEOF
			}
			return nil
		}
		if poll[0].Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 {
			return io.EOF
		}
	}
}

func (s *mediaStream) Interrupt() error {
	return s.connection.Close()
}

func (s *mediaStream) Close() error {
	var closeErr error
	s.closeOnce.Do(func() {
		closeErr = s.connection.Close()
		if s.ring != nil {
			if err := s.ring.Close(); closeErr == nil {
				closeErr = err
			}
		}
	})
	return closeErr
}

func readMediaFrame(reader *bufio.Reader) (mediaFrame, error) {
	var header [frameHeaderSize]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return mediaFrame{}, err
	}
	if string(header[:4]) != "OKVF" || header[4] != 1 {
		return mediaFrame{}, errors.New("invalid OneKVM media frame header")
	}
	if header[5] != 1 && header[5] != 2 {
		length := int(binary.BigEndian.Uint32(header[32:36]))
		if length > 0 && length <= maxFrameBytes {
			_, _ = io.CopyN(io.Discard, reader, int64(length))
		}
		return mediaFrame{}, fmt.Errorf("unexpected media codec ID %d", header[5])
	}
	length := int(binary.BigEndian.Uint32(header[32:36]))
	if length < 1 || length > maxFrameBytes {
		return mediaFrame{}, fmt.Errorf("invalid media frame length %d", length)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(reader, payload); err != nil {
		return mediaFrame{}, err
	}
	duration := time.Duration(binary.BigEndian.Uint32(header[24:28])) * time.Microsecond
	if duration <= 0 || duration > time.Second {
		duration = time.Second / 60
	}
	return mediaFrame{
		Sequence: binary.BigEndian.Uint64(header[8:16]),
		Duration: duration,
		Width:    binary.BigEndian.Uint16(header[28:30]),
		Height:   binary.BigEndian.Uint16(header[30:32]),
		Keyframe: header[6] != 0,
		Codec:    header[5],
		Payload:  payload,
	}, nil
}

func receiveSharedMediaRing(connection *net.UnixConn) (*sharedMediaRing, byte, error) {
	var marker [1]byte
	oob := make([]byte, unix.CmsgSpace(2*int(unsafe.Sizeof(int32(0)))))
	n, oobn, flags, _, err := connection.ReadMsgUnix(marker[:], oob)
	if err != nil {
		return nil, 0, fmt.Errorf("receive shared media ring: %w", err)
	}
	if n != 1 {
		return nil, 0, errors.New("invalid shared media ring handshake")
	}
	if flags&unix.MSG_CTRUNC != 0 {
		return nil, 0, errors.New("truncated shared media ring descriptors")
	}
	if marker[0] != sharedRingMarker {
		return nil, marker[0], nil
	}
	messages, err := unix.ParseSocketControlMessage(oob[:oobn])
	if err != nil {
		return nil, 0, fmt.Errorf("parse shared media descriptors: %w", err)
	}
	var descriptors []int
	for _, message := range messages {
		rights, rightsErr := unix.ParseUnixRights(&message)
		if rightsErr == nil {
			descriptors = append(descriptors, rights...)
		}
	}
	if len(descriptors) != 2 {
		for _, descriptor := range descriptors {
			_ = unix.Close(descriptor)
		}
		return nil, 0, errors.New("shared media ring descriptors are missing")
	}
	for _, descriptor := range descriptors {
		unix.CloseOnExec(descriptor)
	}
	ring, err := openSharedMediaRing(descriptors[0], descriptors[1])
	if err != nil {
		_ = unix.Close(descriptors[0])
		_ = unix.Close(descriptors[1])
		return nil, 0, err
	}
	return ring, 0, nil
}

func openSharedMediaRing(memoryFD, eventFD int) (*sharedMediaRing, error) {
	var status unix.Stat_t
	if err := unix.Fstat(memoryFD, &status); err != nil || status.Size < sharedRingHeaderSize {
		return nil, errors.New("invalid shared media ring size")
	}
	memory, err := unix.Mmap(memoryFD, 0, int(status.Size), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		return nil, fmt.Errorf("map shared media ring: %w", err)
	}
	ring := &sharedMediaRing{
		memoryFD: memoryFD, eventFD: eventFD, memory: memory,
		slotCount:    int(binary.LittleEndian.Uint32(memory[8:12])),
		slotCapacity: int(binary.LittleEndian.Uint32(memory[12:16])),
		stride:       int(binary.LittleEndian.Uint32(memory[16:20])),
	}
	headerSize := int(binary.LittleEndian.Uint32(memory[20:24]))
	valid := string(memory[:4]) == "OKVR" &&
		binary.LittleEndian.Uint32(memory[4:8]) == 1 &&
		headerSize == sharedRingHeaderSize &&
		ring.slotCount >= 2 && ring.slotCount <= 16 &&
		ring.slotCapacity > 0 && ring.slotCapacity <= maxFrameBytes &&
		ring.stride >= sharedRingSlotHeader+ring.slotCapacity &&
		ring.slotCount <= (len(memory)-headerSize)/ring.stride
	if !valid {
		_ = unix.Munmap(memory)
		return nil, errors.New("invalid shared media ring layout")
	}
	return ring, nil
}

func (r *sharedMediaRing) Close() error {
	var closeErr error
	r.closeOnce.Do(func() {
		closeErr = unix.Munmap(r.memory)
		r.memory = nil
		if err := unix.Close(r.eventFD); closeErr == nil {
			closeErr = err
		}
		if err := unix.Close(r.memoryFD); closeErr == nil {
			closeErr = err
		}
	})
	return closeErr
}

func (r *sharedMediaRing) takeNextFrame(videoCodec byte) (mediaFrame, bool, error) {
	for attempt := 0; attempt < 2; attempt++ {
		selected := -1
		oldestSequence := ^uint64(0)
		for index := 0; index < r.slotCount; index++ {
			offset := sharedRingHeaderSize + index*r.stride
			if atomic.LoadUint32(r.uint32At(offset)) != sharedRingStateReady {
				continue
			}
			sequence := binary.LittleEndian.Uint64(r.memory[offset+8 : offset+16])
			if selected < 0 || sequence < oldestSequence {
				selected, oldestSequence = index, sequence
			}
		}
		if selected < 0 {
			if attempt == 0 {
				atomic.StoreUint32(r.uint32At(24), 0)
				continue
			}
			return mediaFrame{}, false, nil
		}
		offset := sharedRingHeaderSize + selected*r.stride
		state := r.uint32At(offset)
		if !atomic.CompareAndSwapUint32(state, sharedRingStateReady, sharedRingStateReading) {
			continue
		}
		payloadSize := int(binary.LittleEndian.Uint32(r.memory[offset+4 : offset+8]))
		sequence := binary.LittleEndian.Uint64(r.memory[offset+8 : offset+16])
		duration := time.Duration(binary.LittleEndian.Uint32(r.memory[offset+24:offset+28])) * time.Microsecond
		width := binary.LittleEndian.Uint16(r.memory[offset+28 : offset+30])
		height := binary.LittleEndian.Uint16(r.memory[offset+30 : offset+32])
		codec := r.memory[offset+32]
		keyframe := r.memory[offset+33] != 0
		if payloadSize < 1 || payloadSize > r.slotCapacity || width == 0 || height == 0 {
			atomic.StoreUint32(state, sharedRingStateFree)
			return mediaFrame{}, false, errors.New("invalid shared media ring frame")
		}
		if codec != videoCodec {
			atomic.StoreUint32(state, sharedRingStateFree)
			if codec == 1 || codec == 2 {
				return mediaFrame{}, false, fmt.Errorf("unexpected shared media codec %d", codec)
			}
			continue
		}
		if duration <= 0 || duration > time.Second {
			duration = time.Second / 60
		}
		payloadOffset := offset + sharedRingSlotHeader
		return mediaFrame{
			Sequence: sequence,
			Duration: duration,
			Width:    width,
			Height:   height,
			Keyframe: keyframe,
			Codec:    codec,
			Payload:  r.memory[payloadOffset : payloadOffset+payloadSize],
			release:  func() { atomic.StoreUint32(state, sharedRingStateFree) },
		}, true, nil
	}
	return mediaFrame{}, false, nil
}

func (r *sharedMediaRing) uint32At(offset int) *uint32 {
	return (*uint32)(unsafe.Pointer(&r.memory[offset]))
}
