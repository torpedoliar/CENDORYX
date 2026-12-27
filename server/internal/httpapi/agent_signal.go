package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/policyrules"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// Doorbell long-poll + outbox upload (ADR 0031, agent-v1 §5/§8, ADR 0044). Both endpoints
// sit behind requireDevice like every other agent call; neither one carries authority —
// the doorbell only says "sync now", the upload only lands what the server can validate.

// signalRequest carries the agent's cursor and how long it is willing to wait. Both fields
// are advisory: the server clamps the hold and answers immediately on any stale cursor.
type signalRequest struct {
	Cursor      string `json:"cursor"`
	HoldSeconds int    `json:"hold_seconds"`
}

type signalResponse struct {
	Reasons     []string `json:"reasons"`
	Cursor      string   `json:"cursor"`
	HoldSeconds int      `json:"hold_seconds"`
}

// handleAgentSignal answers at once when the cursor is stale; otherwise it holds up to
// min(hold_seconds, 270) until a NOTIFY wakes this device (or its group) or the hold
// elapses. A nil hub — tests, or a degraded start — never holds, which keeps every other
// property (cursor answer, best-effort delivery) intact.
func handleAgentSignal(w http.ResponseWriter, r *http.Request, opts Options, dev store.EnrolledDevice) {
	var req signalRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<10))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be JSON with cursor"})
		return
	}
	hold := time.Duration(req.HoldSeconds) * time.Second
	cur, err := store.DecodeCursor(req.Cursor)
	if err != nil {
		// An unreadable cursor is treated as no cursor: answer immediately with the
		// current snapshot instead of holding on a value this server does not understand.
		slog.Info("doorbell cursor unreadable; answering without hold", "device", dev.DeviceID)
		cur = store.Cursor{}
		hold = 0
	}
	hold = max(0, min(hold, store.MaxSignalHold))
	reasons, next, err := opts.Agent.SignalReasons(r.Context(), dev.TenantID, dev.DeviceID, cur)
	if err != nil {
		if errors.Is(err, store.ErrDeviceNotFound) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "device is no longer enrolled"})
			return
		}
		slog.Error("signal snapshot failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "signal failed"})
		return
	}
	if len(reasons) == 0 && hold > 0 && opts.Signals != nil {
		// The server-wide WriteTimeout (10 s) would cut every hold longer than that: the
		// reply is dropped and the agent sees EOF, backs off and loses push delivery.
		// Extend this one response's write deadline to cover the hold plus a margin.
		// ErrNotSupported means the writer has no deadline at all (test recorders): nothing to extend.
		if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(hold + signalWriteMargin)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			slog.Warn("cannot extend the doorbell write deadline; answering without hold", "error", err)
			hold = 0
		}
	}
	if len(reasons) == 0 && hold > 0 && opts.Signals != nil {
		releaseAgentSlot(r) // a waiting phone needs no database
		opts.Signals.Wait(r.Context(), dev.TenantID, dev.DeviceID, next.GroupID, hold)
		// Queue again for the re-check, but never fail a request that was already held.
		release, _ := enterAgentGate(r.Context(), opts.agentSlots)
		defer release()
		// Re-check after the wake: the note itself is not trusted, the state is.
		reasons, next, err = opts.Agent.SignalReasons(r.Context(), dev.TenantID, dev.DeviceID, cur)
		if err != nil {
			slog.Error("signal recheck failed", "error", err)
			writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "signal failed"})
			return
		}
	} else {
		// Answered without holding: say so, so the agent's adaptive hold does not credit
		// this round-trip as a completed hold.
		hold = 0
	}
	if reasons == nil {
		reasons = []string{}
	}
	writeJSON(w, http.StatusOK, signalResponse{Reasons: reasons, Cursor: store.EncodeCursor(next), HoldSeconds: int(hold / time.Second)})
}

// signalWriteMargin is added to a doorbell hold for the per-response write deadline, so the
// re-check and the reply still fit after the full hold elapsed.
const signalWriteMargin = 30 * time.Second

// eventsRequest is the outbox batch: at most 100 events, oldest sequence first, each with a
// client-generated UUID that makes replays idempotent (agent-v1 §8).
type eventsRequest struct {
	Events []wireEvent `json:"events"`
}

type wireEvent struct {
	ClientEventID string          `json:"client_event_id"`
	Kind          string          `json:"kind"`
	Sequence      int64           `json:"sequence"`
	Payload       json.RawMessage `json:"payload"`
	OccurredAt    string          `json:"occurred_at"`
}

type eventResult struct {
	ClientEventID string `json:"client_event_id"`
	Disposition   string `json:"disposition"`
	Reason        string `json:"reason,omitempty"`
}

type eventsResponse struct {
	Results []eventResult `json:"results"`
	// Watermark is the device's highest accepted event sequence after this batch. An
	// agent whose local sequence counter fell behind renumbers its still-unseen events
	// past it (keeping client_event_id and order) instead of retrying out_of_order
	// forever (agent-v1 §8).
	Watermark int64 `json:"watermark"`
}

// handleAgentUploadEvents validates the batch envelope and hands the rest to the store,
// which owns the per-kind whitelist and the ordered, idempotent landing.
func handleAgentUploadEvents(w http.ResponseWriter, r *http.Request, opts Options, dev store.EnrolledDevice) {
	var req eventsRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 512<<10)) // 100 × (16 KiB payload + envelope)
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be JSON with events"})
		return
	}
	if len(req.Events) == 0 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "events must not be empty"})
		return
	}
	if len(req.Events) > 100 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "at most 100 events per batch"})
		return
	}
	// agent-v1 §8: a batch is oldest sequence first, strictly increasing. A batch that
	// is not cannot be a real agent — accepting it would land later events before
	// earlier ones and wedge the queue behind out_of_order retries — so the whole batch
	// is refused and nothing lands.
	for i := 1; i < len(req.Events); i++ {
		if req.Events[i].Sequence <= req.Events[i-1].Sequence {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "events must be ordered by ascending sequence"})
			return
		}
	}
	events := make([]store.AgentEvent, 0, len(req.Events))
	for i, we := range req.Events {
		occurred := opts.Now()
		if we.OccurredAt != "" {
			parsed, err := time.Parse(time.RFC3339, we.OccurredAt)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "event " + strconv.Itoa(i) + " occurred_at must be RFC3339"})
				return
			}
			occurred = parsed
		}
		events = append(events, store.AgentEvent{
			ClientEventID: we.ClientEventID, Kind: we.Kind, Sequence: we.Sequence,
			Payload: we.Payload, OccurredAt: occurred,
		})
	}
	events, refused := refuseUnlicensedLocation(r.Context(), opts, dev, events)
	results, watermark, err := opts.Agent.UploadEvents(r.Context(), dev.TenantID, dev.DeviceID, events, opts.Now())
	if err != nil {
		if errors.Is(err, store.ErrEventBatchTooLarge) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "batch too large"})
			return
		}
		if errors.Is(err, store.ErrDeviceNotFound) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "device is no longer enrolled"})
			return
		}
		slog.Error("event upload failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "upload failed"})
		return
	}
	results = append(results, refused...)
	out := eventsResponse{Results: make([]eventResult, 0, len(results)), Watermark: watermark}
	for _, res := range results {
		out.Results = append(out.Results, eventResult{ClientEventID: res.ClientEventID, Disposition: res.Disposition, Reason: res.Reason})
	}
	writeJSON(w, http.StatusOK, out)
}

// refuseUnlicensedLocation takes location events out of a batch when the edition has no
// location tracking and the group's published policy does not already have it on.
func refuseUnlicensedLocation(ctx context.Context, opts Options, dev store.EnrolledDevice, events []store.AgentEvent) ([]store.AgentEvent, []store.EventResult) {
	if !slices.ContainsFunc(events, func(e store.AgentEvent) bool { return e.Kind == "location" }) ||
		!opts.hasLicenseEnforcement() || !lockedUnder(opts, resolveEffectiveLicense(ctx, opts, dev.TenantID), "location") {
		return events, nil
	}
	if opts.AgentPolicy != nil {
		pol, err := opts.AgentPolicy.PublishedPolicyForGroup(ctx, dev.TenantID, dev.GroupID)
		if err == nil && policyrules.LocationOn(pol.Rules) {
			return events, nil
		}
		if err != nil && !errors.Is(err, store.ErrNoPublishedPolicy) {
			return events, nil // never drop data because a read failed
		}
	}
	kept, refused := []store.AgentEvent{}, []store.EventResult{}
	for _, e := range events {
		if e.Kind == "location" {
			refused = append(refused, store.EventResult{ClientEventID: e.ClientEventID, Disposition: store.EventRejected, Reason: "edition"})
			continue
		}
		kept = append(kept, e)
	}
	return kept, refused
}
