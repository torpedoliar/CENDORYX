package central

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
)

// Channel is the signed transport to the License Server's task endpoints: poll, report, and
// the approved-license report. It performs no action itself; every call is a signed request
// whose response is verified against the authority ring before use.
type Channel struct {
	// ServerURL resolves the license server base URL, or "" when not connected.
	ServerURL func(ctx context.Context) string
	Identity  func() identity.Identity
	Ring      license.KeyRing
	Now       func() time.Time
}

func (c *Channel) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func (c *Channel) base(ctx context.Context) (string, error) {
	if c.ServerURL == nil {
		return "", errors.New("license server URL resolver is not wired")
	}
	base := c.ServerURL(ctx)
	if base == "" {
		return "", errors.New("this installation is not connected to a license server")
	}
	return base, nil
}

// Poll fetches the installation's active tasks.
func (c *Channel) Poll(ctx context.Context) ([]Task, error) {
	base, err := c.base(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := licenseserver.PollTasks(ctx, base, c.Identity(), c.now(), c.Ring)
	if err != nil {
		return nil, err
	}
	out := make([]Task, 0, len(resp.Tasks))
	for _, rt := range resp.Tasks {
		out = append(out, Task{
			TaskID: rt.ID, InstallationID: rt.InstallationID, ActionType: rt.ActionType,
			Params: rt.Params, Status: rt.Status, ExpiresAt: rt.ExpiresAt,
			// The proposal window bounds execution; dropping it here would let a task run
			// outside the window the operator chose on Central.
			WindowStart: rt.WindowStart, WindowEnd: rt.WindowEnd,
		})
	}
	return out, nil
}

// Report sends one status change and returns the signed acknowledgement.
func (c *Channel) Report(ctx context.Context, t Task) error {
	base, err := c.base(ctx)
	if err != nil {
		return err
	}
	// Only the sanitized metadata and a one-line summary travel to Central: a raw error or a
	// path must never leave this installation through a status report.
	payload := licenseserver.TaskReportPayload{
		TaskID:  t.TaskID,
		Status:  t.Status,
		Summary: safeSummary(t),
		Meta:    sanitizeReportMeta(t.ResultMeta),
	}
	_, err = licenseserver.ReportTask(ctx, base, c.Identity(), payload, c.now(), c.Ring)
	return err
}

// ReportApproved reports "approved" and returns the signed license Central issues for it.
func (c *Channel) ReportApproved(ctx context.Context, t Task) (json.RawMessage, error) {
	base, err := c.base(ctx)
	if err != nil {
		return nil, err
	}
	payload := licenseserver.TaskReportPayload{TaskID: t.TaskID, Status: StatusApproved}
	resp, err := licenseserver.ReportTask(ctx, base, c.Identity(), payload, c.now(), c.Ring)
	if err != nil {
		return nil, err
	}
	if len(resp.License) == 0 {
		return nil, errors.New("central returned no signed license for the approved task")
	}
	return resp.License, nil
}
