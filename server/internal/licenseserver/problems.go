package licenseserver

import (
	"context"
	"slices"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

// One compiler of "what is wrong right now", read by /v1/overview and /v1/notifications.
// Nothing is stored per event: a problem disappears when the state behind it is fixed.

const (
	problemExpired             = "expired"
	problemExpiring            = "expiring"
	problemPendingPickup       = "pending_pickup"
	problemDuplicateIdentity   = "duplicate_identity"
	problemSilent              = "silent"
	problemTaskFailed          = "task_failed"
	problemTaskEnded           = "task_ended"
	problemRegistrationExpired = "registration_expired"
	problemNoServer            = "no_server"
	problemBackupFailed        = "backup_failed"
	problemUpdateFailed        = "update_failed"
	// A customer's MDM server did not finish its update.
	problemCustomerUpdateFailed = "customer_update_failed"

	severityCritical = "critical"
	severityWarning  = "warning"
	severityInfo     = "info"

	// problemResolvedWindow is how long a fixed problem stays listed, and how long a failed
	// or refused remote task counts as a problem when nothing succeeded after it.
	problemResolvedWindow = 7 * 24 * time.Hour
)

// problemKinds is every kind: its group category and whether only an Owner sees it.
var problemKinds = map[string]struct {
	Category string
	Owner    bool
}{
	problemExpired:             {Category: "license"},
	problemExpiring:            {Category: "license"},
	problemPendingPickup:       {Category: "license"},
	problemDuplicateIdentity:   {Category: "installation"},
	problemSilent:              {Category: "installation"},
	problemTaskFailed:          {Category: "installation"},
	problemTaskEnded:           {Category: "installation"},
	problemRegistrationExpired: {Category: "customer"},
	problemNoServer:            {Category: "customer"},
	problemBackupFailed:        {Category: "server", Owner: true},
	problemUpdateFailed:        {Category: "server", Owner: true},

	problemCustomerUpdateFailed: {Category: "installation"},
}

type problem struct {
	Kind, Severity string
	// Since is when the problem (at this severity) began; it decides read/unread.
	Since      time.Time
	ResolvedAt *time.Time

	CustomerID, CustomerName         string
	InstallationID, InstallationName string
	Label                            string
	// Days and At are what the overview rows show (days left or silent, and the date).
	Days int
	At   *time.Time
}

// AttentionTask is a remote task that ended badly, as the problem compiler needs it.
type AttentionTask struct {
	InstallationID string
	Status         string // the effective status: an overdue open task counts as expired
	EndedAt        time.Time
	// ResolvedAt is when a later task of the same action succeeded on that server.
	ResolvedAt *time.Time
}

type problemInput struct {
	Customers     []Customer
	Installations []Installation
	RegCodes      []RegistrationCode
	Tasks         []AttentionTask
	Backups       []BackupRun          // newest first
	Updates       []UpdateRun          // newest first
	UpdateReports []StoredUpdateReport // per server, the last received first
}

// stateProblems are the problems of customers, servers and licenses, per server in list order
// and then registration codes.
func stateProblems(now time.Time, in problemInput) []problem {
	custName, active := map[string]string{}, map[string]bool{}
	for _, c := range in.Customers {
		custName[c.ID], active[c.ID] = c.Name, c.Active
	}
	var out []problem
	hasServer := map[string]bool{}
	byInstallation := map[string]problem{}
	reports := reportsByInstallation(in.UpdateReports)
	for _, inst := range in.Installations {
		hasServer[inst.CustomerID] = true
		name := inst.Name
		if name == "" {
			name = inst.ID
		}
		cname := inst.CustomerName
		if cname == "" {
			cname = custName[inst.CustomerID]
		}
		base := problem{CustomerID: inst.CustomerID, CustomerName: cname, InstallationID: inst.ID, InstallationName: name}
		byInstallation[inst.ID] = base
		add := func(kind, severity string, since time.Time, at *time.Time, days int) {
			p := base
			p.Kind, p.Severity, p.Since, p.At, p.Days = kind, severity, since, at, days
			out = append(out, p)
		}

		var expiresAt, lapsedAt *time.Time
		var issuedAt time.Time
		if inst.LatestSetFormat >= license.SetFormatVersion && inst.Aggregate != nil {
			issuedAt = inst.Aggregate.IssuedAt
			if inst.Aggregate.State == "valid" {
				expiresAt = inst.Aggregate.ExpiresAt
			} else {
				lapsedAt = inst.Aggregate.LapsedAt
			}
		} else if l := inst.LatestLicense; l != nil {
			issuedAt = l.IssuedAt
			switch computeAuthoritativeLicenseState(l, now) {
			case "valid", "grace":
				expiresAt = l.ExpiresAt
			case "expired":
				t := l.ExpiresAt.Add(LicenseGraceWindow)
				lapsedAt = &t
			}
		}
		if inst.ExpiringSoon && expiresAt != nil {
			days := int(expiresAt.Sub(now).Hours() / 24)
			severity, since := severityWarning, expiresAt.Add(-ExpiringSoonWindow)
			if days <= 7 {
				severity, since = severityCritical, expiresAt.Add(-8*24*time.Hour)
			}
			// A short license issued inside the window starts being a problem when issued.
			if issuedAt.After(since) {
				since = issuedAt
			}
			add(problemExpiring, severity, since, expiresAt, days)
		}
		// An inactive customer's ended license is expected, not something to act on.
		if lapsedAt != nil && inst.CustomerActive {
			add(problemExpired, severityCritical, *lapsedAt, lapsedAt, 0)
		}
		if inst.DeliveryState == "terbit_belum_diambil" {
			var at *time.Time
			if inst.LatestLicense != nil {
				at = &inst.LatestLicense.IssuedAt
			}
			add(problemPendingPickup, severityWarning, issuedAt, at, 0)
		}
		if inst.DuplicateWarning {
			since := inst.UpdatedAt
			if inst.DuplicateWarningAt != nil {
				since = *inst.DuplicateWarningAt
			}
			add(problemDuplicateIdentity, severityCritical, since, inst.DuplicateWarningAt, 0)
		}
		if severity, since, ok := failedCustomerUpdate(inst, reports[inst.ID]); ok {
			add(problemCustomerUpdateFailed, severity, since, &since, 0)
		}
		if inst.LastCheckinAt != nil && now.Sub(*inst.LastCheckinAt) > overviewSilentAfter {
			add(problemSilent, severityWarning, inst.LastCheckinAt.Add(overviewSilentAfter), inst.LastCheckinAt,
				int(now.Sub(*inst.LastCheckinAt).Hours()/24))
		}
	}

	waitingForServer := map[string]bool{}
	for _, rc := range in.RegCodes {
		if rc.UsedAt == nil && rc.RevokedAt == nil && rc.ExpiresAt.Before(now) && now.Sub(rc.ExpiresAt) <= overviewRegCodeWindow {
			cname := rc.CustomerName
			if cname == "" {
				cname = custName[rc.CustomerID]
			}
			exp := rc.ExpiresAt
			waitingForServer[rc.CustomerID] = true
			out = append(out, problem{Kind: problemRegistrationExpired, Severity: severityInfo, Since: exp,
				CustomerID: rc.CustomerID, CustomerName: cname, Label: rc.CodePrefix, At: &exp})
		}
	}
	for _, c := range in.Customers {
		if active[c.ID] && !hasServer[c.ID] && !waitingForServer[c.ID] {
			out = append(out, problem{Kind: problemNoServer, Severity: severityInfo, Since: c.CreatedAt, CustomerID: c.ID, CustomerName: c.Name})
		}
	}

	for _, t := range in.Tasks {
		p, ok := byInstallation[t.InstallationID]
		if !ok {
			continue
		}
		switch t.Status {
		case TaskStatusFailed, TaskStatusManualCheckRequired, TaskStatusManualRecoveryRequired:
			p.Kind, p.Severity = problemTaskFailed, severityCritical
		case TaskStatusRejected, TaskStatusExpired:
			p.Kind, p.Severity = problemTaskEnded, severityInfo
		default:
			continue
		}
		p.Since = t.EndedAt
		needsPerson := t.Status == TaskStatusManualCheckRequired || t.Status == TaskStatusManualRecoveryRequired
		switch {
		case t.ResolvedAt != nil:
			if now.Sub(*t.ResolvedAt) > problemResolvedWindow {
				continue
			}
			p.ResolvedAt = t.ResolvedAt
		case !needsPerson && now.Sub(t.EndedAt) > problemResolvedWindow:
			continue
		}
		out = append(out, p)
	}
	return out
}

// reportsByInstallation keeps each installation's reports in the order given.
func reportsByInstallation(reports []StoredUpdateReport) map[string][]StoredUpdateReport {
	out := map[string][]StoredUpdateReport{}
	for _, r := range reports {
		out[r.InstallationID] = append(out[r.InstallationID], r)
	}
	return out
}

// failedCustomerUpdate judges a server by its update reports (the last received first); a server
// without any (MDM 0.5.0) by the status in its check-in. A failure is over once the server runs
// the target version, so one that arrives late does not reopen it.
func failedCustomerUpdate(inst Installation, reports []StoredUpdateReport) (severity string, since time.Time, ok bool) {
	reached := func(have, target string) bool {
		c, known := release.CompareSemver(have, target)
		return known && c >= 0
	}
	for _, r := range reports {
		if r.Report.Kind == "ok" || reached(inst.ServerVersion, r.Report.ToVersion) {
			continue
		}
		// A success report counts as well when it came after the failure, or when the server
		// has not checked in since.
		if slices.ContainsFunc(reports, func(done StoredUpdateReport) bool {
			return done.Report.Kind == "ok" && reached(done.Report.ToVersion, r.Report.ToVersion) &&
				(!done.ReceivedAt.Before(r.ReceivedAt) || inst.LastCheckinAt == nil || done.ReceivedAt.After(*inst.LastCheckinAt))
		}) {
			continue
		}
		if r.Report.Kind == "check" || r.Report.Kind == "help" {
			return severityCritical, r.ReceivedAt, true
		}
		return severityWarning, r.ReceivedAt, true
	}
	if len(reports) > 0 || reached(inst.ServerVersion, inst.LastUpdateVersion) {
		return "", since, false
	}
	switch inst.LastUpdateStatus {
	case "failed":
		severity = severityCritical
	case "rolled_back":
		severity = severityWarning
	default:
		return "", since, false
	}
	since = inst.CreatedAt
	if inst.LastUpdateAt != nil {
		since = *inst.LastUpdateAt
	}
	return severity, since, true
}

// runProblem reads a backup or update history (newest first): the newest finished run that
// failed is the open problem; a failure followed by a success is the resolved one.
func runProblem(kind string, now time.Time, n int, run func(int) (status string, finished *time.Time)) []problem {
	var success *time.Time
	for i := range n {
		status, finished := run(i)
		switch {
		case finished == nil:
		case status == "succeeded":
			success = finished
		case status == "failed" || status == "rolled_back":
			p := problem{Kind: kind, Severity: severityCritical, Since: *finished}
			if success != nil {
				if now.Sub(*success) > problemResolvedWindow {
					return nil
				}
				p.ResolvedAt = success
			}
			return []problem{p}
		}
	}
	return nil
}

func buildProblems(now time.Time, in problemInput) []problem {
	out := stateProblems(now, in)
	out = append(out, runProblem(problemBackupFailed, now, len(in.Backups), func(i int) (string, *time.Time) {
		return in.Backups[i].Status, in.Backups[i].FinishedAt
	})...)
	return append(out, runProblem(problemUpdateFailed, now, len(in.Updates), func(i int) (string, *time.Time) {
		return in.Updates[i].Status, in.Updates[i].FinishedAt
	})...)
}

// loadProblemState reads what stateProblems needs from the store.
func loadProblemState(ctx context.Context, st Store, now time.Time) (in problemInput, err error) {
	if in.Customers, err = st.ListCustomers(ctx); err != nil {
		return in, err
	}
	if in.Installations, err = st.ListInstallations(ctx, now); err != nil {
		return in, err
	}
	if in.RegCodes, err = st.ListRegistrationCodes(ctx); err != nil {
		return in, err
	}
	in.UpdateReports, err = st.ListUpdateReports(ctx)
	return in, err
}
