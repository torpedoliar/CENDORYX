package config

import "testing"

func TestLoadDefaults(t *testing.T) {
	t.Setenv("CENDORYX_LISTEN_ADDR", "")
	t.Setenv("CENDORYX_SHUTDOWN_SECONDS", "")
	got, err := Load()
	if err != nil || got.ListenAddr != "127.0.0.1:8080" {
		t.Fatalf("default = %+v, %v", got, err)
	}
}
func TestLoadInvalid(t *testing.T) {
	for _, address := range []string{"0.0.0.0", ":8080", "localhost:0", "localhost:70000", "localhost:abc"} {
		t.Run(address, func(t *testing.T) {
			t.Setenv("CENDORYX_LISTEN_ADDR", address)
			if _, err := Load(); err == nil {
				t.Fatalf("accepted %q", address)
			}
		})
	}
}
