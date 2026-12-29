// Package ble defines the Go interface contract for the CoreBluetooth native module.
package ble

import (
	"context"
	"io"
	"iter"

	"github.com/egoist/mygo/native"
)

// AdapterState represents the CoreBluetooth central manager authorization and power state.
type AdapterState string

const (
	AdapterUnknown      AdapterState = "unknown"
	AdapterResetting    AdapterState = "resetting"
	AdapterUnsupported  AdapterState = "unsupported"
	AdapterUnauthorized AdapterState = "unauthorized"
	AdapterPoweredOff   AdapterState = "powered_off"
	AdapterPoweredOn    AdapterState = "powered_on"
)

// ConnectionState represents the BLE peripheral link state.
type ConnectionState string

const (
	ConnectionDisconnected ConnectionState = "disconnected"
	ConnectionConnecting   ConnectionState = "connecting"
	ConnectionConnected    ConnectionState = "connected"
)

// DeviceInfo describes a known or system-connected BLE peripheral.
type DeviceInfo struct {
	ID   string
	Name string
}

// Advertisement describes a discovered BLE peripheral during scanning.
type Advertisement struct {
	ID           string
	Name         string
	LocalName    string
	RSSI         int
	ServiceUUIDs []string
	Connectable  bool
}

// CharacteristicInfo describes a discovered GATT characteristic.
type CharacteristicInfo struct {
	UUID       string
	Properties []string
}

// ServiceInfo describes a discovered GATT service and its characteristics.
type ServiceInfo struct {
	UUID            string
	Characteristics []CharacteristicInfo
}

// Packet carries a GATT characteristic notification payload.
type Packet struct {
	ServiceUUID string
	CharUUID    string
	Data        []byte
}

// Package errors returned by the native BLE implementation.
var (
	ErrBluetoothOff           = native.NewError("bluetooth_off")
	ErrUnauthorized           = native.NewError("unauthorized")
	ErrUnsupported            = native.NewError("unsupported")
	ErrDeviceNotFound         = native.NewError("device_not_found")
	ErrServiceNotFound        = native.NewError("service_not_found")
	ErrCharacteristicNotFound = native.NewError("characteristic_not_found")
	ErrDisconnected           = native.NewError("disconnected")
	ErrTransmitQueueFull      = native.NewError("transmit_queue_full")
	ErrTimeout                = native.NewError("timeout")
)

// Manager manages CoreBluetooth discovery, retrieval, and peripheral connections.
//
//mygo:native
type Manager interface {
	State() AdapterState
	OnStateChange(fn func(AdapterState)) io.Closer
	RetrievePeripherals(ids []string) []DeviceInfo
	RetrieveConnected(serviceUUIDs []string) []DeviceInfo
	StartScan(onDiscover func(Advertisement)) (ScanHandle, error)
	Connect(ctx context.Context, deviceID string) (Device, error)
}

// ScanHandle stops an active BLE scan when closed.
type ScanHandle interface {
	io.Closer
}

// Device represents a connected BLE peripheral and its GATT operations.
type Device interface {
	io.Closer
	ID() string
	Name() string
	Services() []ServiceInfo
	WriteCharacteristic(ctx context.Context, serviceUUID, charUUID string, data []byte, withResponse bool) error
	ReadCharacteristic(ctx context.Context, serviceUUID, charUUID string) ([]byte, error)
	SetNotify(ctx context.Context, serviceUUID, charUUID string, enabled bool) error
	Notifications(ctx context.Context) iter.Seq2[Packet, error]
	OnConnectionState(fn func(ConnectionState)) io.Closer
}
