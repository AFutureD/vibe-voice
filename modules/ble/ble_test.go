package ble_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"xiaomi-remote/modules/ble"
)

func TestNewManagerAndState(t *testing.T) {
	mgr, err := ble.NewManager()
	if err != nil {
		t.Fatalf("NewManager() failed: %v", err)
	}

	state := mgr.State()
	switch state {
	case ble.AdapterUnknown,
		ble.AdapterResetting,
		ble.AdapterUnsupported,
		ble.AdapterUnauthorized,
		ble.AdapterPoweredOff,
		ble.AdapterPoweredOn:
		// valid AdapterState
	default:
		t.Fatalf("unexpected AdapterState: %q", state)
	}
}

func TestOnStateChangeCloserLifecycle(t *testing.T) {
	mgr, err := ble.NewManager()
	if err != nil {
		t.Fatalf("NewManager() failed: %v", err)
	}

	c1 := mgr.OnStateChange(func(state ble.AdapterState) {
		_ = state
	})
	if c1 == nil {
		t.Fatal("OnStateChange returned nil closer")
	}

	c2 := mgr.OnStateChange(func(state ble.AdapterState) {
		_ = state
	})
	if c2 == nil {
		t.Fatal("second OnStateChange returned nil closer")
	}

	if err := c1.Close(); err != nil {
		t.Fatalf("first Close() returned error: %v", err)
	}
	// Closing a second time must be safe (idempotent or native.ErrClosed).
	_ = c1.Close()

	if err := c2.Close(); err != nil {
		t.Fatalf("second subscriber Close() returned error: %v", err)
	}
}

func TestRetrievePeripheralsEmptyAndInvalid(t *testing.T) {
	mgr, err := ble.NewManager()
	if err != nil {
		t.Fatalf("NewManager() failed: %v", err)
	}

	if got := mgr.RetrievePeripherals(nil); len(got) != 0 {
		t.Fatalf("RetrievePeripherals(nil) = %v, want empty", got)
	}
	if got := mgr.RetrievePeripherals([]string{}); len(got) != 0 {
		t.Fatalf("RetrievePeripherals([]) = %v, want empty", got)
	}
	invalidIDs := []string{
		"",
		"   ",
		"not-a-uuid",
		"180F",
		"zzzzzzzz-zzzz-zzzz-zzzz-zzzzzzzzzzzz",
	}
	if got := mgr.RetrievePeripherals(invalidIDs); len(got) != 0 {
		t.Fatalf("RetrievePeripherals(invalid) = %v, want empty", got)
	}
	// Valid UUID that does not exist in CoreBluetooth cache.
	if got := mgr.RetrievePeripherals([]string{"00000000-0000-0000-0000-000000000000"}); len(got) != 0 {
		t.Fatalf("RetrievePeripherals(unknown UUID) = %v, want empty", got)
	}
}

func TestRetrieveConnectedEmptyAndInvalid(t *testing.T) {
	mgr, err := ble.NewManager()
	if err != nil {
		t.Fatalf("NewManager() failed: %v", err)
	}

	if got := mgr.RetrieveConnected(nil); len(got) != 0 {
		t.Fatalf("RetrieveConnected(nil) = %v, want empty", got)
	}
	if got := mgr.RetrieveConnected([]string{}); len(got) != 0 {
		t.Fatalf("RetrieveConnected([]) = %v, want empty", got)
	}
	invalidUUIDs := []string{
		"",
		"   ",
		"invalid-uuid",
		"123",
		"GGGG",
		"0xZZZZ",
		"not-a-128-bit-uuid-string",
	}
	if got := mgr.RetrieveConnected(invalidUUIDs); len(got) != 0 {
		t.Fatalf("RetrieveConnected(invalid) = %v, want empty", got)
	}

	// Valid 16-bit and 128-bit service UUIDs must not crash even if no devices are connected.
	_ = mgr.RetrieveConnected([]string{
		"180F",
		"AB5E0001-5A21-4F05-BC7D-AF01F617B664",
	})
}

func TestConnectUnknownUUID(t *testing.T) {
	mgr, err := ble.NewManager()
	if err != nil {
		t.Fatalf("NewManager() failed: %v", err)
	}

	cases := []struct {
		name string
		id   string
	}{
		{name: "unknown_uuid", id: "00000000-0000-0000-0000-000000000000"},
		{name: "invalid_uuid", id: "not-a-uuid"},
		{name: "empty_id", id: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			dev, err := mgr.Connect(ctx, tc.id)
			if dev != nil {
				_ = dev.Close()
				t.Fatalf("Connect(%q) unexpectedly returned non-nil device", tc.id)
			}
			if !errors.Is(err, ble.ErrDeviceNotFound) {
				t.Fatalf("Connect(%q) error = %v, want errors.Is(_, ble.ErrDeviceNotFound)", tc.id, err)
			}
		})
	}
}

func TestStartScanHandleOrAdapterError(t *testing.T) {
	mgr, err := ble.NewManager()
	if err != nil {
		t.Fatalf("NewManager() failed: %v", err)
	}

	handle, err := mgr.StartScan(func(adv ble.Advertisement) {
		_ = adv
	})
	if err != nil {
		if !errors.Is(err, ble.ErrBluetoothOff) &&
			!errors.Is(err, ble.ErrUnauthorized) &&
			!errors.Is(err, ble.ErrUnsupported) {
			t.Fatalf("StartScan() returned unexpected error: %v", err)
		}
		return
	}
	if handle == nil {
		t.Fatal("StartScan() returned nil handle without error")
	}
	if err := handle.Close(); err != nil {
		t.Fatalf("ScanHandle.Close() returned error: %v", err)
	}
	// Idempotent second close must not panic.
	_ = handle.Close()
}

