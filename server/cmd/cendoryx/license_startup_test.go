package main

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeStartupEvaluator struct {
	hwmUpdatedBy string
	hwmNow       time.Time
	eff          store.EffectiveLicense
}

func (f *fakeStartupEvaluator) AdvanceLicenseHighWaterMark(_ context.Context, now time.Time, updatedBy string) (time.Time, error) {
	f.hwmNow = now
	f.hwmUpdatedBy = updatedBy
	return now, nil
}

func (f *fakeStartupEvaluator) ResolveEffectiveLicense(context.Context, string, time.Time) store.EffectiveLicense {
	return f.eff
}

func TestInitStartupLicensingAdvancesHWMAndLogsWarnings(t *testing.T) {
	old := slog.Default()
	defer slog.SetDefault(old)

	now := time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC)

	t.Run("legacy v1 warns", func(t *testing.T) {
		var buf bytes.Buffer
		slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
		ev := &fakeStartupEvaluator{eff: store.EffectiveLicense{
			Status:   store.LicenseStatusValid,
			Source:   "instance_license",
			LegacyV1: true,
		}}
		initStartupLicensing(context.Background(), ev, now)
		if ev.hwmUpdatedBy != "server:startup" || !ev.hwmNow.Equal(now) {
			t.Fatalf("HWM call = (%q, %v), want (server:startup, %v)", ev.hwmUpdatedBy, ev.hwmNow, now)
		}
		if !strings.Contains(buf.String(), "legacy v1 license is active") {
			t.Fatalf("expected legacy_v1 warning, got %q", buf.String())
		}
	})

	t.Run("unlicensed warns", func(t *testing.T) {
		var buf bytes.Buffer
		slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
		ev := &fakeStartupEvaluator{eff: store.EffectiveLicense{
			Status: store.LicenseStatusUnlicensed,
		}}
		initStartupLicensing(context.Background(), ev, now)
		if !strings.Contains(buf.String(), "no active license installed") {
			t.Fatalf("expected unlicensed warning, got %q", buf.String())
		}
	})
}
