package licenseserver

import (
	"net/http"
	"sort"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
)

const (
	// overviewSilentAfter: an installation that has checked in before but not for this long needs attention.
	overviewSilentAfter = 7 * 24 * time.Hour
	// overviewRegCodeWindow: expired-unused registration codes older than this are noise, not attention.
	overviewRegCodeWindow = 7 * 24 * time.Hour
	overviewAttentionMax  = 20
	overviewActivityMax   = 8
)

// Overview feeds the console "Ringkasan" page. It is derived from the same list reads the other
// pages use (4 queries, no per-row lookups); the data model has no trial flag, so none is reported.
type Overview struct {
	GeneratedAt time.Time `json:"generated_at"`
	Customers   struct {
		Total    int `json:"total"`
		Active   int `json:"active"`
		Inactive int `json:"inactive"`
	} `json:"customers"`
	Installations struct {
		Total        int `json:"total"`
		CheckedIn24h int `json:"checked_in_24h"`
	} `json:"installations"`
	Licenses struct {
		Active        int `json:"active"`
		Seats         int `json:"seats"`
		Expiring30d   int `json:"expiring_30d"`
		PendingPickup int `json:"pending_pickup"`
	} `json:"licenses"`
	// Delivery counts installations per delivery_state (all four keys always present).
	Delivery       map[string]int      `json:"delivery"`
	Attention      []OverviewAttention `json:"attention"`
	AttentionTotal int                 `json:"attention_total"`
	Activity       []AuditEntry        `json:"activity"`
}

// OverviewAttention is one "Perlu perhatian" row. Kind: expiring | pending_pickup | silent |
// registration_expired | customer_update_failed.
// Severity: danger | warn. Days is the license days left (expiring) or days silent (silent).
type OverviewAttention struct {
	Kind             string     `json:"kind"`
	Severity         string     `json:"severity"`
	CustomerID       string     `json:"customer_id"`
	CustomerName     string     `json:"customer_name"`
	InstallationID   string     `json:"installation_id,omitempty"`
	InstallationName string     `json:"installation_name,omitempty"`
	Label            string     `json:"label,omitempty"`
	Days             int        `json:"days"`
	At               *time.Time `json:"at,omitempty"`
}

func buildOverview(now time.Time, customers []Customer, insts []Installation, regCodes []RegistrationCode, reports []StoredUpdateReport, audit []AuditEntry) Overview {
	var o Overview
	o.GeneratedAt = now
	o.Delivery = map[string]int{"belum_terbit": 0, "terbit_belum_diambil": 0, "terpasang": 0, "dicabut": 0}
	o.Attention = []OverviewAttention{}
	o.Activity = []AuditEntry{}

	for _, c := range customers {
		o.Customers.Total++
		if c.Active {
			o.Customers.Active++
		} else {
			o.Customers.Inactive++
		}
	}
	for _, in := range insts {
		o.Installations.Total++
		if in.LastCheckinAt != nil && now.Sub(*in.LastCheckinAt) <= 24*time.Hour {
			o.Installations.CheckedIn24h++
		}
		o.Delivery[in.DeliveryState]++

		if in.LatestSetFormat >= license.SetFormatVersion && in.Aggregate != nil {
			if in.Aggregate.State == "valid" {
				o.Licenses.Active++
				o.Licenses.Seats += in.Aggregate.SeatsTotal
			}
		} else if l := in.LatestLicense; l != nil {
			if state := computeAuthoritativeLicenseState(l, now); state == "valid" || state == "grace" {
				o.Licenses.Active++
				o.Licenses.Seats += l.Seats
			}
		}
	}

	// The rows the console asks the server for; it counts the other kinds itself.
	var items []OverviewAttention
	for _, p := range stateProblems(now, problemInput{Customers: customers, Installations: insts, RegCodes: regCodes, UpdateReports: reports}) {
		switch p.Kind {
		case problemExpiring:
			o.Licenses.Expiring30d++
		case problemPendingPickup:
			o.Licenses.PendingPickup++
		case problemSilent, problemRegistrationExpired, problemCustomerUpdateFailed:
		default:
			continue
		}
		severity := "warn"
		if p.Severity == severityCritical {
			severity = "danger"
		}
		items = append(items, OverviewAttention{Kind: p.Kind, Severity: severity, CustomerID: p.CustomerID, CustomerName: p.CustomerName,
			InstallationID: p.InstallationID, InstallationName: p.InstallationName, Label: p.Label, Days: p.Days, At: p.At})
	}
	rank := func(a OverviewAttention) int {
		switch {
		case a.Severity == "danger":
			return 0
		case a.Kind == "expiring":
			return 1
		case a.Kind == "pending_pickup":
			return 2
		case a.Kind == "silent":
			return 3
		}
		return 4
	}
	sort.SliceStable(items, func(i, j int) bool { return rank(items[i]) < rank(items[j]) })
	o.AttentionTotal = len(items)
	if len(items) > overviewAttentionMax {
		items = items[:overviewAttentionMax]
	}
	if items != nil {
		o.Attention = items
	}
	if len(audit) > overviewActivityMax {
		audit = audit[:overviewActivityMax]
	}
	if audit != nil {
		o.Activity = audit
	}
	return o
}

func registerOverviewRoute(mux *http.ServeMux, opts Options) {
	mux.Handle("GET /v1/overview", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		ctx := r.Context()
		now := opts.now()
		in, err := loadProblemState(ctx, opts.Store, now)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to build overview")
			return
		}
		audit, err := opts.Store.ListAudit(ctx, overviewActivityMax)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to build overview")
			return
		}
		writeJSON(w, http.StatusOK, buildOverview(now, in.Customers, in.Installations, in.RegCodes, in.UpdateReports, audit))
	}))
}
