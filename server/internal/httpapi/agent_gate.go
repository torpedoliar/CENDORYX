package httpapi

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// Device requests and the dashboard share one database pool, and a whole fleet can check in
// at once (after a server or network outage). Options.AgentSlots caps how many device
// requests hold it, so the rest queue here instead of in front of the dashboard.

// agentQueueWait is how long a device request queues for a slot. It stays below the server's
// 10 s read and write timeouts, so a request that gets in can still be read and answered.
var agentQueueWait = 5 * time.Second

// agentAckPattern is never refused: the Windows agent keeps no record of a result it could
// not deliver, so the server would send the command again and the PC would run it twice.
const agentAckPattern = "POST /v1/agent/commands/{id}/ack"

type agentSlotKey struct{}

// enterAgentGate takes a slot, queuing up to agentQueueWait. ok is false when none came
// free. release is always safe to call and frees the slot once.
func enterAgentGate(ctx context.Context, slots chan struct{}) (release func(), ok bool) {
	if slots == nil {
		return func() {}, true
	}
	wait := time.NewTimer(agentQueueWait)
	defer wait.Stop()
	select {
	case slots <- struct{}{}:
		return sync.OnceFunc(func() { <-slots }), true
	case <-wait.C:
	case <-ctx.Done():
	}
	return func() {}, false
}

// releaseAgentSlot gives the slot back before a request settles into something long that
// needs no database: a held long-poll, a download, a remote session. A no-op elsewhere.
func releaseAgentSlot(r *http.Request) {
	if release, ok := r.Context().Value(agentSlotKey{}).(func()); ok {
		release()
	}
}
