package config

import "testing"

func TestLoadDefaults(t *testing.T) {
	t.Setenv("CENDORYX_LISTEN_ADDR", "")
	t.Setenv("CENDORYX_SHUTDOWN_SECONDS", "")
	t.Setenv("CENDORYX_DEMO_READ_API", "")
	got, err := Load()
	if err != nil || got.ListenAddr != "127.0.0.1:8080" || got.DemoReadAPI {
		t.Fatalf("default = %+v, %v", got, err)
	}
}

func TestLoadInvalid(t *testing.T) {
	for _, address := range []string{"0.0.0.0:0", ":8080", "localhost:0", "localhost:70000", "localhost:abc"} {
		t.Run(address, func(t *testing.T) {
			t.Setenv("CENDORYX_LISTEN_ADDR", address)
			t.Setenv("CENDORYX_SHUTDOWN_SECONDS", "")
			t.Setenv("CENDORYX_DEMO_READ_API", "")
			if _, err := Load(); err == nil {
				t.Fatalf("accepted %q", address)
			}
		})
	}
}

func TestAuthModeGuards(t *testing.T) {
	t.Setenv("CENDORYX_SHUTDOWN_SECONDS", "")
	t.Setenv("CENDORYX_DEMO_READ_API", "")
	t.Setenv("CENDORYX_AUTH_ENABLED", "1")
	t.Setenv("CENDORYX_LISTEN_ADDR", "127.0.0.1:18778")

	t.Run("requires database", func(t *testing.T) {
		t.Setenv("CENDORYX_DATABASE_URL", "")
		if _, err := Load(); err == nil {
			t.Fatal("auth mode without database must fail")
		}
	})
	t.Run("rejects bad session hours", func(t *testing.T) {
		t.Setenv("CENDORYX_DATABASE_URL", "postgres://x")
		t.Setenv("CENDORYX_SESSION_HOURS", "0")
		if _, err := Load(); err == nil {
			t.Fatal("session hours 0 accepted")
		}
	})
	t.Run("allows non-loopback bind when authenticated", func(t *testing.T) {
		t.Setenv("CENDORYX_DATABASE_URL", "postgres://x")
		t.Setenv("CENDORYX_SESSION_HOURS", "12")
		t.Setenv("CENDORYX_LISTEN_ADDR", "0.0.0.0:8443")
		got, err := Load()
		if err != nil || !got.AuthEnabled || got.SessionTTL.Hours() != 12 {
			t.Fatalf("got %+v err %v", got, err)
		}
	})
}

func TestDemoReadAPIGuards(t *testing.T) {
	t.Setenv("CENDORYX_SHUTDOWN_SECONDS", "")
	t.Setenv("CENDORYX_DEMO_READ_API", "1")

	t.Run("rejects non-loopback bind", func(t *testing.T) {
		t.Setenv("CENDORYX_LISTEN_ADDR", "0.0.0.0:8080")
		t.Setenv("CENDORYX_DEMO_TENANT_ID", "00000000-0000-0000-0000-000000000011")
		t.Setenv("CENDORYX_DATABASE_URL", "postgres://x")
		if _, err := Load(); err == nil {
			t.Fatal("expected non-loopback bind to be refused")
		}
	})
	t.Run("requires tenant uuid", func(t *testing.T) {
		t.Setenv("CENDORYX_LISTEN_ADDR", "127.0.0.1:8080")
		t.Setenv("CENDORYX_DEMO_TENANT_ID", "demo")
		t.Setenv("CENDORYX_DATABASE_URL", "postgres://x")
		if _, err := Load(); err == nil {
			t.Fatal("expected tenant uuid requirement")
		}
	})
	t.Run("requires database url", func(t *testing.T) {
		t.Setenv("CENDORYX_LISTEN_ADDR", "127.0.0.1:8080")
		t.Setenv("CENDORYX_DEMO_TENANT_ID", "00000000-0000-0000-0000-000000000011")
		t.Setenv("CENDORYX_DATABASE_URL", "")
		if _, err := Load(); err == nil {
			t.Fatal("expected database url requirement")
		}
	})
	t.Run("accepts loopback with config", func(t *testing.T) {
		t.Setenv("CENDORYX_LISTEN_ADDR", "127.0.0.1:18777")
		t.Setenv("CENDORYX_DEMO_TENANT_ID", "00000000-0000-0000-0000-000000000011")
		t.Setenv("CENDORYX_DATABASE_URL", "postgres://x")
		got, err := Load()
		if err != nil || !got.DemoReadAPI {
			t.Fatalf("got %+v err %v", got, err)
		}
	})
}
