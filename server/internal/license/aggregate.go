package license

import (
	"time"
)

// Aggregate is the pure, deterministic result of evaluating a v3 license set at a
// single instant t (EffectiveTime). AggregateSet(set, t) is shared by the MDM and the
// License Server so both derive identical seats, edition, state and dates.
type Aggregate struct {
	SeatsTotal       int
	Edition          string
	State            State // StateValid or StateExpired; v3 never produces StateGrace
	MaintenanceUntil *time.Time
	ExpiresAt        *time.Time
	Packages         []PackageStatus
}

// PackageStatus is one package of the set as seen at t. Voided packages are absent
// from the set and therefore never listed.
type PackageStatus struct {
	Package  Package
	Counted  bool
	Status   string // PackageStatusActive | PackageStatusExpired
	DaysLeft *int   // whole 24h periods until expires_at for counted term packages; nil otherwise
}

// PackageCounted reports whether pkg contributes seats/edition/maintenance at t.
// Perpetual packages always count. Term packages (monthly, annual, trial) count while
// t <= expires_at (inclusive) and stop the instant t > expires_at: ADR 0066 has no
// grace for v3 capacity, edition, maintenance, or writes.
func PackageCounted(pkg Package, t time.Time) bool {
	if pkg.Term == "perpetual" {
		return true
	}
	if pkg.ExpiresAt == nil {
		return false
	}
	return !t.UTC().After(pkg.ExpiresAt.UTC())
}

// AggregateSet evaluates set at t (ADR 0066 calls this license.Aggregate; Go cannot share
// the name with the Aggregate result type). It does not know about installation revocation; the
// caller layers revoked state (license.connection.Revoked) on top.
func AggregateSet(set Set, t time.Time) Aggregate {
	t = t.UTC()
	out := Aggregate{
		Edition:  "essential",
		State:    StateExpired,
		Packages: make([]PackageStatus, 0, len(set.Packages)),
	}
	editionRank := 0
	hasCounted := false
	for _, pkg := range set.Packages {
		counted := PackageCounted(pkg, t)
		ps := PackageStatus{Package: pkg, Counted: counted, Status: PackageStatusExpired}
		if counted {
			ps.Status = PackageStatusActive
			hasCounted = true
			switch pkg.Kind {
			case PackageKindBase, PackageKindSeats, PackageKindTrial:
				out.SeatsTotal += pkg.Seats
			}
			if pkg.Term == "perpetual" {
				if pkg.MaintenanceUntil != nil {
					m := pkg.MaintenanceUntil.UTC()
					if out.MaintenanceUntil == nil || m.After(*out.MaintenanceUntil) {
						out.MaintenanceUntil = &m
					}
				}
			} else if pkg.ExpiresAt != nil {
				e := pkg.ExpiresAt.UTC()
				if out.ExpiresAt == nil || e.Before(*out.ExpiresAt) {
					out.ExpiresAt = &e
				}
				d := int(e.Sub(t) / (24 * time.Hour))
				if d < 0 {
					d = 0
				}
				ps.DaysLeft = &d
			}
			if pkg.Kind == PackageKindBase || pkg.Kind == PackageKindEdition {
				if r := EditionRank(pkg.Edition); r > editionRank {
					editionRank = r
					out.Edition = pkg.Edition
				}
			}
		}
		out.Packages = append(out.Packages, ps)
	}
	if hasCounted && out.SeatsTotal > 0 {
		out.State = StateValid
	}
	return out
}

// OverCapacity reports whether the installation has more active devices than the
// set's total seats. Equality is not over capacity (enrollment is still refused at
// equality, but dashboard writes stay allowed: ADR 0066 A2).
func (a Aggregate) OverCapacity(devicesUsed int) bool {
	return devicesUsed > a.SeatsTotal
}

// WriteBlocked reports whether v3 rules put the dashboard in read-only mode because
// of capacity or expiry. The caller adds revoked/invalid/unconfigured handling and
// the capacity-only retire exemption (ADR 0066 §3.5 no. 6).
func (a Aggregate) WriteBlocked(devicesUsed int) bool {
	return a.State != StateValid || devicesUsed > a.SeatsTotal
}

// EvaluateSet maps a v3 set at t to the legacy State vocabulary: StateNone when
// licensing is not configured, otherwise StateValid or StateExpired. It never returns
// StateGrace.
func EvaluateSet(set Set, t time.Time, keyConfigured bool) State {
	if !keyConfigured {
		return StateNone
	}
	if AggregateSet(set, t).State == StateValid {
		return StateValid
	}
	return StateExpired
}

// Payload renders the aggregate as a legacy-shaped Payload for callers that consume
// license.Payload (edition gates, seat checks, release eligibility). It is derived
// from the aggregate and must not be passed to Evaluate as if it were a v2 payload:
// the authoritative v3 state is Aggregate.State / EvaluateSet.
//
// Term is "perpetual" when only perpetual packages count, otherwise the term of the
// counted term package with the earliest expires_at.
func (a Aggregate) Payload(set Set) *Payload {
	out := &Payload{
		FormatVersion:          SetFormatVersion,
		InstanceID:             set.SetID,
		InstanceKeyFingerprint: set.InstanceKeyFingerprint,
		KeyID:                  set.KeyID,
		Seats:                  a.SeatsTotal,
		Edition:                a.Edition,
		Term:                   "monthly",
		IssuedAt:               set.IssuedAt.UTC(),
		ExpiresAt:              copyTimePtr(a.ExpiresAt),
		MaintenanceUntil:       copyTimePtr(a.MaintenanceUntil),
	}
	onlyPerpetual := true
	nearestTerm := ""
	for _, ps := range a.Packages {
		if !ps.Counted {
			continue
		}
		if ps.Package.Term != "perpetual" {
			onlyPerpetual = false
			if a.ExpiresAt != nil && ps.Package.ExpiresAt != nil && ps.Package.ExpiresAt.UTC().Equal(*a.ExpiresAt) {
				if nearestTerm == "" {
					nearestTerm = ps.Package.Term
				}
			}
		}
	}
	switch {
	case onlyPerpetual && a.SeatsTotal > 0:
		out.Term = "perpetual"
	case nearestTerm != "":
		out.Term = nearestTerm
	}
	return out
}

func copyTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
