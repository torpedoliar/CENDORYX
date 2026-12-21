package licenseserver

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// ADR 0066 §7: reminder thresholds in descending days-before-expiry.
var packageExpiryThresholds = []int{60, 30, 14, 7, 1}

// LifecycleSetDB is the optional store extension implemented by *store.PG for v3 set
// persistence, notice ack bookkeeping, and deduplicated package expiry reminders. Keeping
// it separate from LifecycleDB preserves compatibility with legacy in-memory test fakes.
type LifecycleSetDB interface {
	GetInstalledLicenseSet(ctx context.Context) (*store.InstalledLicenseSet, error)
	ListInstalledLicensePackages(ctx context.Context) ([]license.Package, error)
	InstallLicenseSet(ctx context.Context, raw []byte, set license.Set, convertedFromV2 bool, graceForfeitedUntil *time.Time, now time.Time) (license.SetVerdict, error)
	RecordLegacyV2LicenseSet(ctx context.Context, raw []byte, payload license.Payload, now time.Time) error
	RecordLicenseReminders(ctx context.Context, primary store.LicenseReminderEntry, alsoMark []store.LicenseReminderEntry, now time.Time) (bool, error)
	ListLicenseReminders(ctx context.Context, thresholds []string, since time.Time) ([]store.LicenseReminderEntry, error)
	RaiseLicenseAlert(ctx context.Context, kind, severity, summary string, now time.Time) error
}

// EvaluateLicenseSetReminders evaluates expiry, void, trial-supersede, and v2-grace-forfeiture
// reminders for an installed v3 set at effNow, writing deduplicated entries to
// license_reminder_log and queueing instance alerts via store.RaiseLicenseAlert.
// Alert delivery targets remain governed strictly by tenant_settings / instance defaults.
func EvaluateLicenseSetReminders(
	ctx context.Context,
	db LifecycleSetDB,
	prevPkgs []license.Package,
	newSet *license.Set,
	graceForfeitedUntil *time.Time,
	effNow time.Time,
) {
	if db == nil || newSet == nil {
		return
	}
	t := effNow.UTC()

	// 1. Detect packages present in prevPkgs that are absent from newSet (void or trial_superseded).
	if len(prevPkgs) > 0 {
		nextIDs := make(map[string]bool, len(newSet.Packages))
		hasNewBase := false
		for _, p := range newSet.Packages {
			nextIDs[ids.Normalize(p.PackageID)] = true
			if p.Kind == license.PackageKindBase {
				hasNewBase = true
			}
		}
		for _, prev := range prevPkgs {
			pid := ids.Normalize(prev.PackageID)
			if pid == "" || nextIDs[pid] {
				continue
			}
			if prev.Kind == license.PackageKindTrial && hasNewBase {
				entry := store.LicenseReminderEntry{
					PackageID: pid,
					Threshold: "trial_superseded",
					Ref:       fmt.Sprintf("superseded@%d", newSet.Sequence),
					AlertKind: "license.trial_superseded",
				}
				if _, err := db.RecordLicenseReminders(ctx, entry, nil, t); err != nil {
					slog.Warn("record trial superseded reminder failed", "package_id", pid, "error", err)
				}
				continue
			}
			entry := store.LicenseReminderEntry{
				PackageID: pid,
				Threshold: "voided",
				Ref:       fmt.Sprintf("voided@%d", newSet.Sequence),
				AlertKind: "license.package_voided",
			}
			inserted, err := db.RecordLicenseReminders(ctx, entry, nil, t)
			if err != nil {
				slog.Warn("record package void reminder failed", "package_id", pid, "error", err)
				continue
			}
			if inserted {
				summary := fmt.Sprintf(
					"Paket lisensi %s (%s, %d seat, edisi %s) dicabut pada set #%d. Kuota atau fitur efektif dapat berkurang seketika; hubungi operator License Server untuk penyesuaian paket.",
					shortPackageRef(pid), prev.Kind, prev.Seats, prev.Edition, newSet.Sequence,
				)
				if err := db.RaiseLicenseAlert(ctx, "license.package_voided", "warning", summary, t); err != nil {
					slog.Warn("raise package void alert failed", "package_id", pid, "error", err)
				}
			}
		}
	}

	// 2. Evaluate expiry & threshold windows for every term package in newSet.
	for _, pkg := range newSet.Packages {
		if pkg.Term == "perpetual" || pkg.ExpiresAt == nil {
			continue
		}
		pid := ids.Normalize(pkg.PackageID)
		exp := pkg.ExpiresAt.UTC()
		if t.After(exp) {
			ref := "expired@" + exp.Format(time.RFC3339)
			alertKind := "license.package_expired"
			summary := fmt.Sprintf(
				"Paket lisensi %s (%s, %d seat, edisi %s) berakhir pada %s UTC. Tidak ada masa tenggang pada format v3; perpanjang paket melalui License Server agar kuota/fitur kembali aktif.",
				shortPackageRef(pid), pkg.Kind, pkg.Seats, pkg.Edition, exp.Format("2006-01-02 15:04"),
			)
			if pkg.Kind == license.PackageKindBase && graceForfeitedUntil != nil {
				alertKind = "license.v2_grace_forfeited"
				summary = fmt.Sprintf(
					"Lisensi v2 (%s, %d seat, edisi %s) berakhir %s UTC dan masa tenggang 14 hari (hingga %s UTC) hangus setelah konversi ke format v3. Status menjadi kedaluwarsa dan dashboard masuk mode baca-saja sampai paket base diperpanjang.",
					shortPackageRef(pid), pkg.Seats, pkg.Edition, exp.Format("2006-01-02"), graceForfeitedUntil.UTC().Format("2006-01-02"),
				)
			}
			entry := store.LicenseReminderEntry{
				PackageID: pid,
				Threshold: "expired",
				Ref:       ref,
				AlertKind: alertKind,
			}
			inserted, err := db.RecordLicenseReminders(ctx, entry, nil, t)
			if err != nil {
				slog.Warn("record package expiry reminder failed", "package_id", pid, "error", err)
				continue
			}
			if inserted {
				if err := db.RaiseLicenseAlert(ctx, alertKind, "warning", summary, t); err != nil {
					slog.Warn("raise package expiry alert failed", "package_id", pid, "error", err)
				}
			}
			continue
		}

		// Package still valid at t <= exp: find all passed thresholds in {60, 30, 14, 7, 1}.
		var passed []int
		for _, days := range packageExpiryThresholds {
			windowStart := exp.Add(-time.Duration(days) * 24 * time.Hour)
			if !t.Before(windowStart) {
				passed = append(passed, days)
			}
		}
		if len(passed) == 0 {
			continue
		}
		// passed is ordered largest -> smallest; last entry is the most urgent threshold.
		urgent := passed[len(passed)-1]
		ref := exp.Format(time.RFC3339)
		primary := store.LicenseReminderEntry{
			PackageID: pid,
			Threshold: strconv.Itoa(urgent) + "d",
			Ref:       ref,
			AlertKind: "license.package_expiring",
		}
		var also []store.LicenseReminderEntry
		for _, d := range passed[:len(passed)-1] {
			also = append(also, store.LicenseReminderEntry{
				PackageID: pid,
				Threshold: strconv.Itoa(d) + "d",
				Ref:       ref,
				AlertKind: "license.package_expiring",
			})
		}
		inserted, err := db.RecordLicenseReminders(ctx, primary, also, t)
		if err != nil {
			slog.Warn("record package expiring reminder failed", "package_id", pid, "error", err)
			continue
		}
		if inserted {
			daysLeft := int(exp.Sub(t) / (24 * time.Hour))
			if daysLeft < 0 {
				daysLeft = 0
			}
			summary := fmt.Sprintf(
				"Paket lisensi %s (%s, %d seat, edisi %s) akan berakhir dalam <=%d hari (sisa %d hari, berakhir %s UTC). Perpanjang sebelum tanggal berakhir agar kapasitas/edisi tidak berkurang seketika.",
				shortPackageRef(pid), pkg.Kind, pkg.Seats, pkg.Edition, urgent, daysLeft, exp.Format("2006-01-02 15:04"),
			)
			if err := db.RaiseLicenseAlert(ctx, "license.package_expiring", "warning", summary, t); err != nil {
				slog.Warn("raise package expiring alert failed", "package_id", pid, "error", err)
			}
		}
	}
}

// LicenseReminderBanner is the safe UI reminder DTO returned in GET /v1/license.reminders.
type LicenseReminderBanner struct {
	ID            string  `json:"id"`
	Kind          string  `json:"kind"` // expiring | expired | voided | trial_superseded
	Severity      string  `json:"severity"`
	PackageID     string  `json:"package_id"`
	PackageKind   string  `json:"package_kind,omitempty"`
	Seats         int     `json:"seats,omitempty"`
	Edition       string  `json:"edition,omitempty"`
	ExpiresAt     *string `json:"expires_at,omitempty"`
	DaysLeft      *int    `json:"days_left,omitempty"`
	ThresholdDays *int    `json:"threshold_days,omitempty"`
	Sequence      *int64  `json:"sequence,omitempty"`
}

// BuildLicenseReminders builds active banner reminder items from a verified v3 aggregate
// and recent void/trial-superseded events recorded in license_reminder_log.
func BuildLicenseReminders(set license.Set, effNow time.Time, events []store.LicenseReminderEntry) []LicenseReminderBanner {
	t := effNow.UTC()
	agg := license.AggregateSet(set, t)
	out := make([]LicenseReminderBanner, 0, len(agg.Packages)+len(events))

	for _, ps := range agg.Packages {
		p := ps.Package
		if p.Term == "perpetual" || p.ExpiresAt == nil {
			continue
		}
		exp := p.ExpiresAt.UTC()
		expStr := exp.Format(time.RFC3339)
		if !ps.Counted && t.After(exp) {
			d := 0
			out = append(out, LicenseReminderBanner{
				ID:          fmt.Sprintf("expired:%s:%s", p.PackageID, expStr),
				Kind:        "expired",
				Severity:    "danger",
				PackageID:   p.PackageID,
				PackageKind: p.Kind,
				Seats:       p.Seats,
				Edition:     p.Edition,
				ExpiresAt:   &expStr,
				DaysLeft:    &d,
			})
			continue
		}
		if ps.Counted {
			urgent := 0
			for _, days := range packageExpiryThresholds {
				if !t.Before(exp.Add(-time.Duration(days) * 24 * time.Hour)) {
					urgent = days
				}
			}
			if urgent > 0 {
				var dl int
				if ps.DaysLeft != nil {
					dl = *ps.DaysLeft
				}
				thr := urgent
				sev := "warning"
				if urgent <= 7 {
					sev = "danger"
				}
				out = append(out, LicenseReminderBanner{
					ID:            fmt.Sprintf("expiring:%s:%s:%dd", p.PackageID, expStr, urgent),
					Kind:          "expiring",
					Severity:      sev,
					PackageID:     p.PackageID,
					PackageKind:   p.Kind,
					Seats:         p.Seats,
					Edition:       p.Edition,
					ExpiresAt:     &expStr,
					DaysLeft:      &dl,
					ThresholdDays: &thr,
				})
			}
		}
	}

	activeIDs := make(map[string]bool, len(set.Packages))
	for _, p := range set.Packages {
		activeIDs[ids.Normalize(p.PackageID)] = true
	}
	for _, ev := range events {
		pid := ids.Normalize(ev.PackageID)
		if activeIDs[pid] {
			continue
		}
		seq := set.Sequence
		if idx := strings.LastIndex(ev.Ref, "@"); idx >= 0 {
			if parsed, err := strconv.ParseInt(ev.Ref[idx+1:], 10, 64); err == nil {
				seq = parsed
			}
		}
		// Show voided/superseded banner for events from the current set sequence (or recent).
		if seq != set.Sequence && seq > 0 {
			continue
		}
		s := seq
		sev := "warning"
		if ev.Threshold == "trial_superseded" {
			sev = "info"
		}
		out = append(out, LicenseReminderBanner{
			ID:        fmt.Sprintf("%s:%s:%s", ev.Threshold, pid, ev.Ref),
			Kind:      ev.Threshold,
			Severity:  sev,
			PackageID: pid,
			Sequence:  &s,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func shortPackageRef(id string) string {
	if len(id) <= 13 {
		return id
	}
	return id[:8] + "..." + id[len(id)-4:]
}
