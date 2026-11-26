package remote

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func DialWSForTest(addr, path, key string) (*Conn, error) {
	raw, err := net.Dial("tcp", addr)
	if err != nil {
		return nil, err
	}
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", path, addr, key)
	if _, err := io.WriteString(raw, req); err != nil {
		_ = raw.Close()
		return nil, err
	}
	br := bufio.NewReader(raw)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = raw.Close()
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	wantAccept := base64.StdEncoding.EncodeToString(sum[:])
	if got := resp.Header.Get("Sec-WebSocket-Accept"); got != wantAccept {
		_ = raw.Close()
		return nil, fmt.Errorf("bad Sec-WebSocket-Accept %q", got)
	}
	return wrapConn(raw, br), nil
}

func (c *Conn) WriteBinaryMasked(data []byte) error {
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	return c.writeFrameMaybeMasked(OpBinary, data, true, mask)
}

func dialTestWS(t *testing.T, url string) *Conn {
	t.Helper()
	// Upgrade over raw httptest listener using AcceptWS-compatible client handshake.
	u := strings.TrimPrefix(url, "http://")
	path := "/"
	if i := strings.IndexByte(u, '/'); i >= 0 {
		path = u[i:]
		u = u[:i]
	}
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	key := base64.StdEncoding.EncodeToString(nonce)
	c, err := DialWSForTest(u, path, key)
	if err != nil {
		t.Fatalf("dial ws %s: %v", url, err)
	}
	return c
}

func TestAcceptWSAndExchangeFrames(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := AcceptWS(w, r)
		if err != nil {
			t.Errorf("AcceptWS: %v", err)
			return
		}
		defer c.Close(CloseNormal, "bye")
		for {
			op, data, err := c.ReadMessage()
			if err != nil {
				return
			}
			if op == OpBinary {
				_ = c.WriteBinary(data)
			}
		}
	}))
	defer srv.Close()

	c := dialTestWS(t, srv.URL)
	defer c.Close(CloseNormal, "done")

	// Exercise small, medium (126 extended), and >65KB (64-bit extended) masked frames.
	for _, size := range []int{10, 300, 70_000} {
		msg := bytes.Repeat([]byte{0x5a, 0xa5}, size/2)
		if err := c.WriteBinaryMasked(msg); err != nil {
			t.Fatalf("WriteBinaryMasked(%d): %v", size, err)
		}
		op, got, err := c.ReadMessage()
		if err != nil || op != OpBinary || !bytes.Equal(got, msg) {
			t.Fatalf("echo(%d): op=%d len=%d err=%v", size, op, len(got), err)
		}
	}
	_ = sha1.Size
	_ = binary.BigEndian
	_ = io.EOF
}
