package freepi

import "testing"

func TestLoginModeDefaultsToConnect(t *testing.T) {
	SetSettings(Settings{})
	if got := CurrentSettings().LoginMode; got != "connect" {
		t.Fatalf("default login mode = %q, want connect", got)
	}
}

func TestLoginModeCanSelectDevice(t *testing.T) {
	SetSettings(Settings{LoginMode: "device"})
	if got := CurrentSettings().LoginMode; got != "device" {
		t.Fatalf("explicit login mode = %q, want device", got)
	}
}

func TestInvalidLoginModeFallsBackToConnect(t *testing.T) {
	SetSettings(Settings{LoginMode: "invalid"})
	if got := CurrentSettings().LoginMode; got != "connect" {
		t.Fatalf("invalid login mode = %q, want connect", got)
	}
}
