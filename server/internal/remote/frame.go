package remote

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"unicode/utf8"
)

const (
	FrameVersion         byte = 1
	HeaderBytes               = 14
	MaxFramePayloadBytes      = 2 << 20 // 2 MiB
	MaxInputPayloadBytes      = 4096

	FrameKindH264Config byte = 1
	FrameKindH264Key    byte = 2
	FrameKindH264Delta  byte = 3
	FrameKindJPEG       byte = 4
	FrameKindControl    byte = 5
	FrameKindInput      byte = 6
)

var (
	ErrBadFrame      = errors.New("malformed remote frame")
	ErrFrameTooLarge = errors.New("remote frame exceeds max size")
	ErrBadInput      = errors.New("invalid remote input payload")
)

type InputPayload struct {
	Op         string   `json:"op"`
	X          *float64 `json:"x,omitempty"`
	Y          *float64 `json:"y,omitempty"`
	X1         *float64 `json:"x1,omitempty"`
	Y1         *float64 `json:"y1,omitempty"`
	X2         *float64 `json:"x2,omitempty"`
	Y2         *float64 `json:"y2,omitempty"`
	DurationMs *int     `json:"duration_ms,omitempty"`
	Text       *string  `json:"text,omitempty"`
	Action     string   `json:"action,omitempty"`
}

type Frame struct {
	Kind    byte
	Seq     uint32
	TsMs    uint64
	Payload []byte
}

func validFrameKind(k byte) bool {
	return k >= FrameKindH264Config && k <= FrameKindInput
}

func validUnitCoord(v *float64) bool {
	return v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) && *v >= 0 && *v <= 1
}

// ValidateInputPayload verifies a Task 23 FrameKindInput JSON body before relaying to the agent.
func ValidateInputPayload(raw []byte) error {
	if len(raw) == 0 || len(raw) > MaxInputPayloadBytes {
		return ErrBadInput
	}
	var in InputPayload
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return fmt.Errorf("%w: %v", ErrBadInput, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return ErrBadInput
	}
	switch in.Op {
	case "tap":
		if !validUnitCoord(in.X) || !validUnitCoord(in.Y) ||
			in.X1 != nil || in.Y1 != nil || in.X2 != nil || in.Y2 != nil ||
			in.DurationMs != nil || in.Text != nil || in.Action != "" {
			return ErrBadInput
		}
	case "swipe":
		if !validUnitCoord(in.X1) || !validUnitCoord(in.Y1) ||
			!validUnitCoord(in.X2) || !validUnitCoord(in.Y2) ||
			in.X != nil || in.Y != nil || in.Text != nil || in.Action != "" {
			return ErrBadInput
		}
		if in.DurationMs != nil && (*in.DurationMs < 60 || *in.DurationMs > 1200) {
			return ErrBadInput
		}
	case "text":
		if in.Text == nil || !utf8.ValidString(*in.Text) || len(*in.Text) > 1000 || utf8.RuneCountInString(*in.Text) > 500 ||
			in.X != nil || in.Y != nil || in.X1 != nil || in.Y1 != nil ||
			in.X2 != nil || in.Y2 != nil || in.DurationMs != nil || in.Action != "" {
			return ErrBadInput
		}
	case "action":
		if (in.Action != "back" && in.Action != "home" && in.Action != "recents") ||
			in.X != nil || in.Y != nil || in.X1 != nil || in.Y1 != nil ||
			in.X2 != nil || in.Y2 != nil || in.DurationMs != nil || in.Text != nil {
			return ErrBadInput
		}
	default:
		return ErrBadInput
	}
	return nil
}

func EncodeInputFrame(seq uint32, tsMs uint64, in InputPayload) ([]byte, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	if err := ValidateInputPayload(body); err != nil {
		return nil, err
	}
	return EncodeFrame(Frame{Kind: FrameKindInput, Seq: seq, TsMs: tsMs, Payload: body})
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
