package store

import (
	"context"
	"testing"
	"time"
)

// Two agent builds can share a version name, so the device list and detail carry the build
// number the heartbeat reported.
func TestDeviceCarriesAgentBuildNumber(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := openReleaseProbe(t, ctx)
	id := r.enroll("phone", "android").DeviceID
	build := int64(30)
	if err := r.app.RecordHeartbeat(ctx, probeTenantA, id, Heartbeat{AgentVersion: "0.5.0", AgentVersionCode: &build}, time.Now()); err != nil {
		t.Fatal(err)
	}
	detail, err := r.app.GetDevice(ctx, probeTenantA, id)
	if err != nil {
		t.Fatal(err)
	}
	if detail.AgentVersionCode == nil || *detail.AgentVersionCode != build {
		t.Errorf("detail build = %v, want %d", detail.AgentVersionCode, build)
	}
	list, err := r.app.ListDevices(ctx, probeTenantA, Filter{}, 200, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range list.Devices {
		if d.ID == id {
			if d.AgentVersionCode == nil || *d.AgentVersionCode != build {
				t.Errorf("list build = %v, want %d", d.AgentVersionCode, build)
			}
			return
		}
	}
	t.Fatal("device not listed")
}
