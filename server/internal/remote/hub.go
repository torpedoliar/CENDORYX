package remote

import (
	"context"
	"errors"
	"sync"
	"time"
)

var (
	ErrDeviceBusy            = errors.New("device already has an active remote session")
	ErrSessionNotFound       = errors.New("remote session is not open")
	ErrViewerAlreadyAttached = errors.New("viewer already attached to remote session")
	ErrAgentAlreadyAttached  = errors.New("agent already attached to remote session")
)

const (
	viewerQueueCap = 6
	pingInterval   = 20 * time.Second
)

// OnStopFunc runs once when a reserved session closes, letting the HTTP layer finalize DB
// state and record device.remote.stop audit entries.
type OnStopFunc func(ctx context.Context, tenantID, sessionID, reason string)

type Hub struct {
	mu       sync.Mutex
	sessions map[string]*relaySession
	byDevice map[string]string
	onStop   OnStopFunc
	closed   bool
}

type relaySession struct {
	hub      *Hub
	tenantID string
	deviceID string
	id       string
	idleDur  time.Duration

	mu          sync.Mutex
	agent       *Conn
	viewer      *Conn
	lastConfig  []byte
	lastControl []byte
	lastActive  time.Time
	stopOnce    sync.Once
	done        chan struct{}

	sendMu sync.Mutex
	queue  [][]byte
	notify chan struct{}
}

func NewHub(onStop OnStopFunc) *Hub {
	return &Hub{
		sessions: make(map[string]*relaySession),
		byDevice: make(map[string]string),
		onStop:   onStop,
	}
}

func (h *Hub) Reserve(tenantID, deviceID, sessionID string, maxIdleSeconds int) error {
	if maxIdleSeconds <= 0 {
		maxIdleSeconds = 300
	}
	return h.reserveDuration(tenantID, deviceID, sessionID, time.Duration(maxIdleSeconds)*time.Second)
}

func (h *Hub) reserveDuration(tenantID, deviceID, sessionID string, idleDur time.Duration) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return ErrSessionNotFound
	}
	if _, busy := h.byDevice[deviceID]; busy {
		return ErrDeviceBusy
	}
	s := &relaySession{
		hub:        h,
		tenantID:   tenantID,
		deviceID:   deviceID,
		id:         sessionID,
		idleDur:    idleDur,
		lastActive: time.Now(),
		done:       make(chan struct{}),
		notify:     make(chan struct{}, 1),
	}
	h.sessions[sessionID] = s
	h.byDevice[deviceID] = sessionID
	go s.watchIdle()
	return nil
}

func (h *Hub) lookup(tenantID, deviceID, sessionID string) (*relaySession, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[sessionID]
	if !ok || s.tenantID != tenantID || s.deviceID != deviceID {
		return nil, ErrSessionNotFound
	}
	return s, nil
}

func (h *Hub) HasDevice(deviceID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, busy := h.byDevice[deviceID]
	return busy
}

func (h *Hub) CanAttachViewer(tenantID, deviceID, sessionID string) error {
	s, err := h.lookup(tenantID, deviceID, sessionID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.viewer != nil {
		return ErrViewerAlreadyAttached
	}
	return nil
}

func (h *Hub) CanAttachAgent(tenantID, deviceID, sessionID string) error {
	s, err := h.lookup(tenantID, deviceID, sessionID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agent != nil {
		return ErrAgentAlreadyAttached
	}
	return nil
}

// AttachViewer attaches the single allowed browser WebSocket and blocks until the session
// ends or the viewer disconnects.
func (h *Hub) AttachViewer(tenantID, deviceID, sessionID string, c *Conn) error {
	s, err := h.lookup(tenantID, deviceID, sessionID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.viewer != nil {
		s.mu.Unlock()
		return ErrViewerAlreadyAttached
	}
	s.viewer = c
	s.lastActive = time.Now()
	cfg := s.lastConfig
	ctrl := s.lastControl
	s.mu.Unlock()

	if len(cfg) > 0 {
		s.enqueue(cfg, FrameKindH264Config)
	}
	if len(ctrl) > 0 {
		s.enqueue(ctrl, FrameKindControl)
	}

	go s.viewerWriteLoop(c)
	for {
		_, payload, rerr := c.ReadMessage()
		if rerr != nil {
			s.closeReason("viewer_closed")
			return nil
		}
		if f, err := DecodeFrame(payload); err == nil && f.Kind == FrameKindControl {
			s.touch()
		}
	}
}

// AttachAgent attaches the single device WebSocket and relays incoming binary frames until
// disconnect or session stop.
func (h *Hub) AttachAgent(tenantID, deviceID, sessionID string, c *Conn) error {
	s, err := h.lookup(tenantID, deviceID, sessionID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.agent != nil {
		s.mu.Unlock()
		return ErrAgentAlreadyAttached
	}
	s.agent = c
	s.lastActive = time.Now()
	s.mu.Unlock()

	for {
		op, payload, rerr := c.ReadMessage()
		if rerr != nil {
			s.closeReason("agent_closed")
			return nil
		}
		if op != OpBinary {
			continue
		}
		f, derr := DecodeFrame(payload)
		if derr != nil {
			s.closeReason("bad_frame")
			return derr
		}
		s.touch()
		s.mu.Lock()
		if f.Kind == FrameKindH264Config {
			cp := make([]byte, len(payload))
			copy(cp, payload)
			s.lastConfig = cp
		} else if f.Kind == FrameKindControl {
			cp := make([]byte, len(payload))
			copy(cp, payload)
			s.lastControl = cp
		}
		hasViewer := s.viewer != nil
		s.mu.Unlock()

		if hasViewer {
			cp := make([]byte, len(payload))
			copy(cp, payload)
			s.enqueue(cp, f.Kind)
		}
	}
}

func (h *Hub) Stop(sessionID, reason string) {
	h.mu.Lock()
	s := h.sessions[sessionID]
	h.mu.Unlock()
	if s != nil {
		s.closeReason(reason)
	}
}

func (h *Hub) Close() {
	h.mu.Lock()
	h.closed = true
	all := make([]*relaySession, 0, len(h.sessions))
	for _, s := range h.sessions {
		all = append(all, s)
	}
	h.mu.Unlock()
	for _, s := range all {
		s.closeReason("server_shutdown")
	}
}

func (s *relaySession) touch() {
	s.mu.Lock()
	s.lastActive = time.Now()
	s.mu.Unlock()
}

// enqueue bounds the outbound viewer queue to viewerQueueCap. Under backpressure, the oldest
// droppable delta/JPEG frame is evicted first while config/key/control frames stay intact.
func (s *relaySession) enqueue(raw []byte, kind byte) {
	s.sendMu.Lock()
	if len(s.queue) >= viewerQueueCap {
		dropIdx := -1
		for i, item := range s.queue {
			if len(item) >= 2 && (item[1] == FrameKindH264Delta || item[1] == FrameKindJPEG) {
				dropIdx = i
				break
			}
		}
		if dropIdx >= 0 {
			s.queue = append(s.queue[:dropIdx], s.queue[dropIdx+1:]...)
		} else if kind == FrameKindH264Delta || kind == FrameKindJPEG {
			s.sendMu.Unlock()
			return
		} else {
			s.queue = s.queue[1:]
		}
	}
	s.queue = append(s.queue, raw)
	s.sendMu.Unlock()
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *relaySession) popFrame() []byte {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if len(s.queue) == 0 {
		return nil
	}
	f := s.queue[0]
	s.queue = s.queue[1:]
	return f
}

func (s *relaySession) viewerWriteLoop(c *Conn) {
	ping := time.NewTicker(pingInterval)
	defer ping.Stop()
	for {
		for {
			f := s.popFrame()
			if f == nil {
				break
			}
			if err := c.WriteBinary(f); err != nil {
				s.closeReason("viewer_write_error")
				return
			}
		}
		select {
		case <-s.done:
			return
		case <-s.notify:
		case <-ping.C:
			if err := c.WritePing(); err != nil {
				s.closeReason("viewer_ping_error")
				return
			}
		}
	}
}

func (s *relaySession) watchIdle() {
	tick := min(s.idleDur/4, 5*time.Second)
	if tick < 10*time.Millisecond {
		tick = 10 * time.Millisecond
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
			s.mu.Lock()
			expired := time.Since(s.lastActive) >= s.idleDur
			s.mu.Unlock()
			if expired {
				s.closeReason("idle_timeout")
				return
			}
		}
	}
}

func (s *relaySession) closeReason(reason string) {
	s.stopOnce.Do(func() {
		close(s.done)
		s.hub.mu.Lock()
		if cur, ok := s.hub.sessions[s.id]; ok && cur == s {
			delete(s.hub.sessions, s.id)
			if s.hub.byDevice[s.deviceID] == s.id {
				delete(s.hub.byDevice, s.deviceID)
			}
		}
		s.hub.mu.Unlock()

		s.mu.Lock()
		v, a := s.viewer, s.agent
		s.mu.Unlock()
		if v != nil {
			_ = v.Close(CloseNormal, reason)
		}
		if a != nil {
			_ = a.Close(CloseNormal, reason)
		}
		if s.hub.onStop != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			s.hub.onStop(ctx, s.tenantID, s.id, reason)
		}
	})
}
