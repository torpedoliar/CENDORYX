package main

import (
	"context"
	"strings"

	"github.com/cendoryx/cendoryx/server/internal/central"
	"github.com/cendoryx/cendoryx/server/internal/settings"
)

// centralTaskAPI adapts the task runner to the HTTP surface. It exposes only the operations the
// instance-admin routes need; the runner itself owns persistence, gating, and execution.
type centralTaskAPI struct {
	runner *central.TaskRunner
}

func (a centralTaskAPI) ListTasks(ctx context.Context) ([]central.Task, error) {
	return a.runner.ListTasks(ctx)
}

func (a centralTaskAPI) ApproveAndExecute(ctx context.Context, taskID, actorEmail string) error {
	return a.runner.ApproveAndExecute(ctx, taskID, actorEmail)
}

func (a centralTaskAPI) Reject(ctx context.Context, taskID, actorEmail, reason string) error {
	return a.runner.Reject(ctx, taskID, actorEmail, reason)
}

// approvalModeFor falls back to a readable mode when the row predates mode recording.
func approvalModeFor(t central.Task) string {
	if strings.HasPrefix(t.ApprovedBy, "policy:") {
		return "policy"
	}
	if t.ApprovedBy == "" {
		return ""
	}
	return "admin"
}

func (a centralTaskAPI) PollOnce(ctx context.Context) error {
	return a.runner.PollOnceFromServer(ctx)
}

// FinalizeAsyncUpgrade lets the update reconciliation resolve an async upgrade task once the
// updater's own run record is terminal.
func (a centralTaskAPI) FinalizeAsyncUpgrade(ctx context.Context, taskID, updaterRunID string, out central.UpdateRunOutcome, toVersion, errMessage string) (bool, error) {
	return a.runner.FinalizeAsyncUpgrade(ctx, taskID, updaterRunID, out, toVersion, errMessage)
}

// liveCentralPolicy reads the local approval policy from instance settings. Every flag
// defaults to false, so an installation that never configured the policy denies auto-approval.
func liveCentralPolicy(live *settings.Service) func() central.Policy {
	return func() central.Policy {
		s := live.Current()
		return central.Policy{
			AutoApproveSyncLicense: s.CentralAutoApproveSyncLicense,
			AutoApproveBackup:      s.CentralAutoApproveBackup,
			AutoApproveUpgrade:     s.CentralAutoApproveUpgrade,
			WindowEnabled:          s.CentralMaintenanceWindowOn,
			WindowStart:            s.CentralMaintenanceWindowStart,
			WindowEnd:              s.CentralMaintenanceWindowEnd,
			Timezone:               s.CentralMaintenanceWindowTimezone,
		}
	}
}
