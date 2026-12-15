package main

import (
	"net"
	"testing"
	"time"
)

func TestMachineMeasuresEveryResource(t *testing.T) {
	result, err := measureMachine(t.TempDir(), 200*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if result.Threads < 1 || result.CPUSingleMBps <= 0 || result.CPUMultiMBps <= 0 || result.MemoryCopyGBps <= 0 || result.DiskWriteMBps <= 0 || result.DiskRandomWriteIOPS <= 0 {
		t.Fatalf("a measure is missing: %+v", result)
	}
}

func TestNetworkMeasuresThroughputAndLatencyToAPeer(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go serve(listener)
	result, err := measureNetwork(listener.Addr().String(), 200*time.Millisecond, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if result.ThroughputMbps <= 0 || result.LatencyMicrosecond < 0 {
		t.Fatalf("a measure is missing: %+v", result)
	}
}

func TestNetworkFailsWithoutAPeer(t *testing.T) {
	if _, err := measureNetwork("127.0.0.1:1", time.Millisecond, 100*time.Millisecond); err == nil {
		t.Fatal("a missing peer was measured")
	}
}
