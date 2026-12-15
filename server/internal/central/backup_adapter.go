package central

import (
	"context"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// RunnerAdapter adapts the existing local backup runner to the narrow Backup interface. The
// archive stays on the customer's installation; the executor only ever sees the fields below.
type RunnerAdapter struct {
	Runner interface {
		RunNow(ctx context.Context, trigger, triggeredBy string) (store.BackupRun, error)
	}
}

func (a RunnerAdapter) RunNow(ctx context.Context, trigger, triggeredBy string) (BackupRunResult, error) {
	if a.Runner == nil {
		return BackupRunResult{}, errBackupNotWired
	}
	run, err := a.Runner.RunNow(ctx, trigger, triggeredBy)
	if err != nil {
		return BackupRunResult{}, err
	}
	return BackupRunResult{
		ID: run.ID, Status: run.Status, FileName: run.FileName,
		SizeBytes: run.SizeBytes, SHA256: run.SHA256, FinishedAt: run.FinishedAt,
	}, nil
}
