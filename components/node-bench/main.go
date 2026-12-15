// Command node-bench measures a node of a Kubernetes cluster for KubePhos: the speed of its
// processor, memory and disk, and of the network to another node. It needs no privilege,
// prints one JSON object on standard output and exits.
//
//	node-bench machine [-scratch DIR] [-seconds N]
//	node-bench serve [-port P] [-for DURATION]
//	node-bench network -peer HOST:PORT [-seconds N]
package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Machine is what the machine command measures.
type Machine struct {
	Threads int `json:"threads"`
	// CPU hashing speed with SHA-256, in MB/s, on one thread and on every thread.
	CPUSingleMBps float64 `json:"cpuSingleMBps"`
	CPUMultiMBps  float64 `json:"cpuMultiMBps"`
	// MemoryCopyGBps is the speed of copying a buffer larger than the processor caches.
	MemoryCopyGBps float64 `json:"memoryCopyGBps"`
	// DiskWriteMBps writes a file and waits for the disk to keep it; DiskRandomWriteIOPS
	// writes 4 KiB blocks at random places, each kept before the next.
	DiskWriteMBps       float64 `json:"diskWriteMBps"`
	DiskRandomWriteIOPS float64 `json:"diskRandomWriteIOPS"`
}

// Network is what the network command measures towards a peer.
type Network struct {
	ThroughputMbps     float64 `json:"throughputMbps"`
	LatencyMicrosecond float64 `json:"latencyMicroseconds"`
}

const (
	hashBlock      = 64 << 10
	memoryBuffer   = 256 << 20
	sequentialFile = 256 << 20
	randomFile     = 64 << 20
	randomBlock    = 4 << 10
	// Requests of the network protocol: discard what follows, or echo it byte by byte.
	requestThroughput = 't'
	requestLatency    = 'l'
)

func main() {
	if len(os.Args) < 2 {
		fail(errors.New("usage: node-bench machine|serve|network"))
	}
	var (
		result any
		err    error
	)
	flags := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	switch os.Args[1] {
	case "machine":
		scratch := flags.String("scratch", os.TempDir(), "directory for the disk measures")
		seconds := flags.Int("seconds", 4, "duration of each measure")
		_ = flags.Parse(os.Args[2:])
		result, err = measureMachine(*scratch, time.Duration(*seconds)*time.Second)
	case "serve":
		port := flags.Int("port", 5201, "TCP port")
		lifetime := flags.Duration("for", 2*time.Minute, "how long to serve")
		_ = flags.Parse(os.Args[2:])
		listener, listenErr := net.Listen("tcp", fmt.Sprintf(":%d", *port))
		if listenErr != nil {
			fail(listenErr)
		}
		time.AfterFunc(*lifetime, func() { _ = listener.Close() })
		serve(listener)
		result = map[string]string{"served": lifetime.String()}
	case "network":
		peer := flags.String("peer", "", "address of a node-bench serve")
		seconds := flags.Int("seconds", 5, "duration of the throughput measure")
		_ = flags.Parse(os.Args[2:])
		result, err = measureNetwork(*peer, time.Duration(*seconds)*time.Second, 30*time.Second)
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fail(err)
	}
	_ = json.NewEncoder(os.Stdout).Encode(result)
}

func fail(err error) {
	_ = json.NewEncoder(os.Stdout).Encode(map[string]string{"error": err.Error()})
	os.Exit(1)
}

func measureMachine(scratch string, duration time.Duration) (Machine, error) {
	result := Machine{Threads: runtime.NumCPU()}
	result.CPUSingleMBps = hashSpeed(1, duration)
	result.CPUMultiMBps = hashSpeed(result.Threads, duration)
	result.MemoryCopyGBps = copySpeed(duration)
	var err error
	if result.DiskWriteMBps, err = sequentialWrite(filepath.Join(scratch, "sequential")); err != nil {
		return result, fmt.Errorf("disk write: %w", err)
	}
	if result.DiskRandomWriteIOPS, err = randomWrites(filepath.Join(scratch, "random"), duration); err != nil {
		return result, fmt.Errorf("disk random writes: %w", err)
	}
	return result, nil
}

// hashSpeed hashes on threads goroutines for duration, in MB/s altogether.
func hashSpeed(threads int, duration time.Duration) float64 {
	var total atomic.Int64
	var workers sync.WaitGroup
	start := time.Now()
	deadline := start.Add(duration)
	for range threads {
		workers.Add(1)
		go func() {
			defer workers.Done()
			block := make([]byte, hashBlock)
			for time.Now().Before(deadline) {
				for range 16 {
					sum := sha256.Sum256(block)
					block[0] = sum[0]
				}
				total.Add(16 * hashBlock)
			}
		}()
	}
	workers.Wait()
	return float64(total.Load()) / 1e6 / time.Since(start).Seconds()
}

// copySpeed copies a buffer larger than the caches for duration, in GB/s.
func copySpeed(duration time.Duration) float64 {
	source, target := make([]byte, memoryBuffer), make([]byte, memoryBuffer)
	for index := range source {
		source[index] = byte(index)
	}
	copy(target, source)
	var copied int64
	start := time.Now()
	for time.Since(start) < duration {
		copy(target, source)
		copied += memoryBuffer
	}
	return float64(copied) / 1e9 / time.Since(start).Seconds()
}

// sequentialWrite writes a file in large blocks and waits for the disk to keep it, in MB/s.
func sequentialWrite(path string) (float64, error) {
	file, err := os.Create(path)
	if err != nil {
		return 0, err
	}
	defer os.Remove(path)
	defer file.Close()
	block := make([]byte, 4<<20)
	for index := range block {
		block[index] = byte(rand.Uint32())
	}
	start := time.Now()
	for written := 0; written < sequentialFile; written += len(block) {
		if _, err := file.Write(block); err != nil {
			return 0, err
		}
	}
	if err := file.Sync(); err != nil {
		return 0, err
	}
	return float64(sequentialFile) / 1e6 / time.Since(start).Seconds(), nil
}

// randomWrites writes 4 KiB blocks at random places of a file for duration, each kept on
// the disk before the next, in operations per second. The file is on the disk before the
// clock starts: otherwise the first synced write would also flush the whole file.
func randomWrites(path string, duration time.Duration) (float64, error) {
	defer os.Remove(path)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	// Closes the file open when the function returns: the synced one after the reopening.
	defer func() { _ = file.Close() }()
	if _, err := file.Write(make([]byte, randomFile)); err != nil {
		return 0, err
	}
	if err := file.Sync(); err != nil {
		return 0, err
	}
	if err := file.Close(); err != nil {
		return 0, err
	}
	if file, err = os.OpenFile(path, os.O_WRONLY|os.O_SYNC, 0); err != nil {
		return 0, err
	}
	block := make([]byte, randomBlock)
	operations := 0
	start := time.Now()
	for time.Since(start) < duration {
		offset := int64(rand.IntN(randomFile/randomBlock)) * randomBlock
		if _, err := file.WriteAt(block, offset); err != nil {
			return 0, err
		}
		operations++
	}
	return float64(operations) / time.Since(start).Seconds(), nil
}

// serve answers network measures until the listener closes.
func serve(listener net.Listener) {
	for {
		connection, err := listener.Accept()
		if err != nil {
			return
		}
		go func() {
			defer connection.Close()
			request := make([]byte, 1)
			if _, err := io.ReadFull(connection, request); err != nil {
				return
			}
			switch request[0] {
			case requestThroughput:
				received, _ := io.Copy(io.Discard, connection)
				_ = binary.Write(connection, binary.BigEndian, received)
			case requestLatency:
				_, _ = io.Copy(connection, connection)
			}
		}()
	}
}

// measureNetwork sends to peer for duration, then measures round trips, waiting up to
// patience for the peer to listen.
func measureNetwork(peer string, duration, patience time.Duration) (Network, error) {
	if peer == "" {
		return Network{}, errors.New("a peer address is required")
	}
	var result Network
	connection, err := dial(peer, patience)
	if err != nil {
		return result, err
	}
	block := make([]byte, 128<<10)
	start := time.Now()
	_, err = connection.Write([]byte{requestThroughput})
	var sent int64
	for err == nil && time.Since(start) < duration {
		var written int
		written, err = connection.Write(block)
		sent += int64(written)
	}
	if err == nil {
		err = connection.(*net.TCPConn).CloseWrite()
	}
	var received int64
	if err == nil {
		err = binary.Read(connection, binary.BigEndian, &received)
	}
	elapsed := time.Since(start)
	_ = connection.Close()
	if err != nil {
		return result, fmt.Errorf("throughput: %w", err)
	}
	result.ThroughputMbps = float64(received) * 8 / 1e6 / elapsed.Seconds()

	if connection, err = dial(peer, patience); err != nil {
		return result, err
	}
	defer connection.Close()
	_ = connection.(*net.TCPConn).SetNoDelay(true)
	if _, err := connection.Write([]byte{requestLatency}); err != nil {
		return result, fmt.Errorf("latency: %w", err)
	}
	rounds := make([]time.Duration, 0, 1000)
	echo := make([]byte, 1)
	for begin := time.Now(); len(rounds) < 1000 && time.Since(begin) < 3*time.Second; {
		sentAt := time.Now()
		if _, err := connection.Write(echo); err != nil {
			return result, fmt.Errorf("latency: %w", err)
		}
		if _, err := io.ReadFull(connection, echo); err != nil {
			return result, fmt.Errorf("latency: %w", err)
		}
		rounds = append(rounds, time.Since(sentAt))
	}
	slices.Sort(rounds)
	result.LatencyMicrosecond = float64(rounds[len(rounds)/2].Microseconds())
	return result, nil
}

func dial(peer string, patience time.Duration) (net.Conn, error) {
	deadline := time.Now().Add(patience)
	for {
		connection, err := net.DialTimeout("tcp", peer, 5*time.Second)
		if err == nil {
			return connection, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("could not reach %s: %w", peer, err)
		}
		time.Sleep(time.Second)
	}
}
