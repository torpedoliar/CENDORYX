package remote

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	FrameVersion         byte = 1
	HeaderBytes               = 14
	MaxFramePayloadBytes      = 2 << 20 // 2 MiB

	FrameKindH264Config byte = 1
	FrameKindH264Key    byte = 2
	FrameKindH264Delta  byte = 3
	FrameKindJPEG       byte = 4
	FrameKindControl    byte = 5
)

var (
	ErrBadFrame      = errors.New("malformed remote frame")
	ErrFrameTooLarge = errors.New("remote frame exceeds max size")
)

type Frame struct {
	Kind    byte
	Seq     uint32
	TsMs    uint64
	Payload []byte
}

func validFrameKind(k byte) bool {
	return k >= FrameKindH264Config && k <= FrameKindControl
}

func EncodeFrame(f Frame) ([]byte, error) {
	if !validFrameKind(f.Kind) {
		return nil, fmt.Errorf("%w: unknown kind %d", ErrBadFrame, f.Kind)
	}
	if len(f.Payload) > MaxFramePayloadBytes {
		return nil, ErrFrameTooLarge
	}
	out := make([]byte, HeaderBytes+len(f.Payload))
	out[0] = FrameVersion
	out[1] = f.Kind
	binary.BigEndian.PutUint32(out[2:6], f.Seq)
	binary.BigEndian.PutUint64(out[6:14], f.TsMs)
	copy(out[HeaderBytes:], f.Payload)
	return out, nil
}

func DecodeFrame(raw []byte) (Frame, error) {
	if len(raw) < HeaderBytes {
		return Frame{}, fmt.Errorf("%w: truncated header (%d bytes)", ErrBadFrame, len(raw))
	}
	if raw[0] != FrameVersion {
		return Frame{}, fmt.Errorf("%w: unsupported version %d", ErrBadFrame, raw[0])
	}
	kind := raw[1]
	if !validFrameKind(kind) {
		return Frame{}, fmt.Errorf("%w: unknown kind %d", ErrBadFrame, kind)
	}
	if len(raw)-HeaderBytes > MaxFramePayloadBytes {
		return Frame{}, ErrFrameTooLarge
	}
	return Frame{
		Kind:    kind,
		Seq:     binary.BigEndian.Uint32(raw[2:6]),
		TsMs:    binary.BigEndian.Uint64(raw[6:14]),
		Payload: raw[HeaderBytes:],
	}, nil
}

func EncodeControlFrame(seq uint32, tsMs uint64, payload map[string]any) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return EncodeFrame(Frame{Kind: FrameKindControl, Seq: seq, TsMs: tsMs, Payload: body})
}
