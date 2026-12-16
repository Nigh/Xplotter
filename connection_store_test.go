package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestConnectionStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Xplotter", "last-connection.json")
	want := savedConnection{Host: "192.0.2.8", Serial: "A1SN123", AccessCode: "sample-access-code"}
	if err := writeConnectionFile(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := readConnectionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("loaded connection = %+v, want %+v", got, want)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if (runtime.GOOS == "windows" && strings.Contains(string(data), want.AccessCode)) || strings.Contains(string(data), "_pin") {
		t.Fatal("plain access code or certificate fingerprints appeared in saved connection settings")
	}
}

func TestConnectionStoreIgnoresLegacyFingerprints(t *testing.T) {
	path := filepath.Join(t.TempDir(), "last-connection.json")
	data := `{"host":"192.0.2.8","serial":"A1SN123","mqtt_pin":"old","ftp_pin":"old"}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readConnectionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != (savedConnection{Host: "192.0.2.8", Serial: "A1SN123"}) {
		t.Fatalf("legacy settings loaded as %+v", got)
	}
}

func TestConnectionStoreRejectsInvalidAndUnknownData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "last-connection.json")
	if _, err := readConnectionFile(path); err != nil {
		t.Fatalf("missing settings error = %v", err)
	}
	if err := writeConnectionFile(path, savedConnection{Host: "printer.local"}); err == nil {
		t.Fatal("invalid connection settings were saved")
	}
	if err := os.WriteFile(path, []byte(`{"host":"192.0.2.8","serial":"A1SN123","mqtt_pin":"`+strings.Repeat("a", 64)+`","ftp_pin":"`+strings.Repeat("b", 64)+`","access_token":"secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readConnectionFile(path); err == nil {
		t.Fatal("unknown credential field was accepted")
	}
}
