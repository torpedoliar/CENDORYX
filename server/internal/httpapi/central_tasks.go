package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/central"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// CentralTasks is the MDM side of the central console task queue: it reads persisted tasks and
// lets an instance admin approve or reject one. Approval is the only way a mutating task runs;
// every mutation route requires an instance-admin session and the write-origin guard.
type CentralTasks interface {
	ListTasks(ctx context.Context) ([]central.Task, error)
	ApproveAndExecute(ctx context.Context, taskID, actorEmail string) error
	Reject(ctx context.Context, taskID, actorEmail, reason string) error
	PollOnce(ctx context.Context) error
}

func registerCentralTaskRoutes(mux *http.ServeMux, opts Options) {
	if opts.CentralTasks == nil {
		return
	}
	tasks := opts.CentralTasks
	mux.Handle("GET /v1/instance/central-tasks", requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, _ store.Session) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		list, err := tasks.ListTasks(ctx)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, statusResponse{Status: "unavailable", Reason: "could not read the task queue"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tasks": list})
	}))
	mux.Handle("POST /v1/instance/central-tasks/{id}/approve", requireWriteOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			id := ids.Normalize(r.PathValue("id"))
			if !ids.IsUUID(id) {
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "invalid task id"})
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			defer cancel()
			switch err := tasks.ApproveAndExecute(ctx, id, s.Email); {
			case err == nil:
				w.WriteHeader(http.StatusNoContent)
			case errors.Is(err, central.ErrApprovalActorRequired):
				writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "approval requires a signed-in instance admin"})
			case errors.Is(err, central.ErrTaskNotFound):
				writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "task not found"})
			case errors.Is(err, central.ErrApprovalNotAllowed):
				writeJSON(w, http.StatusConflict, statusResponse{Status: "not_pending", Reason: "task is not awaiting approval"})
			case errors.Is(err, central.ErrTaskExpired):
				writeJSON(w, http.StatusConflict, statusResponse{Status: "expired", Reason: "task expired or is outside its window"})
			case errors.Is(err, central.ErrActionNotExecutable):
				writeJSON(w, http.StatusConflict, statusResponse{Status: "not_executable", Reason: "this action is not executable in this release; the task stays pending"})
			default:
				writeJSON(w, http.StatusBadGateway, statusResponse{Status: "execution_failed", Reason: "task execution failed"})
			}
		}).ServeHTTP(w, r)
	}), opts))
	mux.Handle("POST /v1/instance/central-tasks/{id}/reject", requireWriteOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			id := ids.Normalize(r.PathValue("id"))
			if !ids.IsUUID(id) {
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "invalid task id"})
				return
			}
			var in struct {
				Reason string `json:"reason"`
			}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
			d.DisallowUnknownFields()
			if err := d.Decode(&in); err != nil {
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be {reason}"})
				return
			}
			if len(in.Reason) > 500 {
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "reason must be <= 500 chars"})
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			defer cancel()
			switch err := tasks.Reject(ctx, id, s.Email, strings.TrimSpace(in.Reason)); {
			case err == nil:
				w.WriteHeader(http.StatusNoContent)
			case errors.Is(err, central.ErrApprovalActorRequired):
				writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "rejection requires a signed-in instance admin"})
			case errors.Is(err, central.ErrTaskNotFound):
				writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "task not found"})
			case errors.Is(err, central.ErrApprovalNotAllowed):
				writeJSON(w, http.StatusConflict, statusResponse{Status: "not_pending", Reason: "task is not awaiting approval"})
			default:
				writeJSON(w, http.StatusBadGateway, statusResponse{Status: "report_failed", Reason: "could not report the rejection"})
			}
		}).ServeHTTP(w, r)
	}), opts))
	mux.Handle("POST /v1/instance/central-tasks/poll", requireWriteOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, _ store.Session) {
			ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			defer cancel()
			if err := tasks.PollOnce(ctx); err != nil {
				writeJSON(w, http.StatusBadGateway, statusResponse{Status: "unavailable", Reason: "could not refresh the task queue"})
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}).ServeHTTP(w, r)
	}), opts))
}
