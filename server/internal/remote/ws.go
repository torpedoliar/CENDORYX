package remote

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	OpContinuation byte = 0x0
	OpText         byte = 0x1
	OpBinary       byte = 0x2
	OpClose        byte = 0x8
	OpPing         byte = 0x9
	OpPong         byte = 0xA

	CloseNormal uint16 = 1000
	ClosePolicy uint16 = 1008

	wsGUID            = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	maxWSMessageBytes = HeaderBytes + MaxFramePayloadBytes + 1024
)

var (
	ErrNotWebSocket = errors.New("not a valid WebSocket upgrade request")
	ErrClosed       = errors.New("websocket closed")
)

type Conn struct {
	raw       net.Conn
	r         *bufio.Reader
	wmu       sync.Mutex
	closeOnce sync.Once
}

func wrapConn(raw net.Conn, r *bufio.Reader) *Conn {
	return &Conn{raw: raw, r: r}
}

// AcceptWS performs an RFC 6455 HTTP/1.1 upgrade via http.ResponseController.Hijack and clears
// any HTTP server read/write deadlines so the long-lived stream manages its own timeouts.
func AcceptWS(w http.ResponseWriter, r *http.Request) (*Conn, error) {
	if r.Method != http.MethodGet {
		return nil, ErrNotWebSocket
	}
	if !headerContainsToken(r.Header.Get("Connection"), "upgrade") ||
		!strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") ||
		strings.TrimSpace(r.Header.Get("Sec-WebSocket-Version")) != "13" {
		return nil, ErrNotWebSocket
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		return nil, ErrNotWebSocket
	}

	rc := http.NewResponseController(w)
	rawConn, rw, err := rc.Hijack()
	if err != nil {
		return nil, fmt.Errorf("hijack failed: %w", err)
	}
	_ = rawConn.SetDeadline(time.Time{})

	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, err := rw.WriteString(resp); err != nil {
		_ = rawConn.Close()
		return nil, err
	}
	if err := rw.Flush(); err != nil {
		_ = rawConn.Close()
		return nil, err
	}
	return wrapConn(rawConn, rw.Reader), nil
}

func headerContainsToken(v, token string) bool {
	for _, part := range strings.Split(v, ",") {
		if strings.EqualFold(strings.TrimSpace(part), token) {
			return true
		}
	}
	return false
}

// ReadMessage reads one complete data message (text or binary), automatically answering ping
// frames and returning ErrClosed on close frames.
func (c *Conn) ReadMessage() (byte, []byte, error) {
	var msgOp byte
	var acc []byte
	for {
		fin, op, payload, err := c.readFrame()
		if err != nil {
			return 0, nil, err
		}
		switch op {
		case OpPing:
			_ = c.writeFrame(OpPong, payload)
			continue
		case OpPong:
			continue
		case OpClose:
			_ = c.Close(CloseNormal, "peer_closed")
			return 0, nil, ErrClosed
		case OpText, OpBinary:
			if msgOp != 0 {
				return 0, nil, errors.New("interleaved non-continuation frame")
			}
			msgOp = op
			acc = append(acc, payload...)
		case OpContinuation:
			if msgOp == 0 {
				return 0, nil, errors.New("unexpected continuation frame")
			}
			if len(acc)+len(payload) > maxWSMessageBytes {
				return 0, nil, ErrFrameTooLarge
			}
			acc = append(acc, payload...)
		default:
			return 0, nil, fmt.Errorf("unsupported opcode %d", op)
		}
		if fin {
			return msgOp, acc, nil
		}
	}
}

func (c *Conn) readFrame() (bool, byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.r, hdr[:]); err != nil {
		return false, 0, nil, err
	}
	fin := (hdr[0] & 0x80) != 0
	op := hdr[0] & 0x0F
	masked := (hdr[1] & 0x80) != 0
	plen := uint64(hdr[1] & 0x7F)
	switch plen {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.r, ext[:]); err != nil {
			return false, 0, nil, err
		}
		plen = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.r, ext[:]); err != nil {
			return false, 0, nil, err
		}
		plen = binary.BigEndian.Uint64(ext[:])
	}
	if plen > maxWSMessageBytes {
		return false, 0, nil, ErrFrameTooLarge
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(c.r, mask[:]); err != nil {
			return false, 0, nil, err
		}
	}
	payload := make([]byte, int(plen))
	if _, err := io.ReadFull(c.r, payload); err != nil {
		return false, 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return fin, op, payload, nil
}

func (c *Conn) WriteBinary(data []byte) error {
	return c.writeFrame(OpBinary, data)
}

func (c *Conn) WritePing() error {
	return c.writeFrame(OpPing, nil)
}

func (c *Conn) writeFrame(op byte, payload []byte) error {
	return c.writeFrameMaybeMasked(op, payload, false, [4]byte{})
}

func (c *Conn) writeFrameMaybeMasked(op byte, payload []byte, masked bool, mask [4]byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_ = c.raw.SetWriteDeadline(time.Now().Add(10 * time.Second))
	defer func() { _ = c.raw.SetWriteDeadline(time.Time{}) }()

	var head [14]byte
	head[0] = 0x80 | op
	n := len(payload)
	hl := 2
	maskBit := byte(0)
	if masked {
		maskBit = 0x80
	}
	switch {
	case n < 126:
		head[1] = maskBit | byte(n)
	case n <= 0xFFFF:
		head[1] = maskBit | 126
		binary.BigEndian.PutUint16(head[2:4], uint16(n))
		hl = 4
	default:
		head[1] = maskBit | 127
		binary.BigEndian.PutUint64(head[2:10], uint64(n))
		hl = 10
	}
	if masked {
		copy(head[hl:hl+4], mask[:])
		hl += 4
	}
	if _, err := c.raw.Write(head[:hl]); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	if !masked {
		_, err := c.raw.Write(payload)
		return err
	}
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = payload[i] ^ mask[i%4]
	}
	_, err := c.raw.Write(buf)
	return err
}

func (c *Conn) Close(code uint16, reason string) error {
	c.closeOnce.Do(func() {
		if len(reason) > 100 {
			reason = reason[:100]
		}
		buf := make([]byte, 2+len(reason))
		binary.BigEndian.PutUint16(buf[:2], code)
		copy(buf[2:], reason)
		_ = c.writeFrame(OpClose, buf)
		_ = c.raw.Close()
	})
	return nil
}
