package clusterbenchmark

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// RemoteMachine executes commands over the VM's verified SSH connection. Input is
// transferred through SSH; no package manager or container runtime is needed on the VM.
type RemoteMachine func(context.Context, string, io.Reader) (string, error)
type MachineBinary func(architecture string) ([]byte, error)

// BundledMachineBinary supplies the same node-bench executable used in cluster pods.
func BundledMachineBinary(architecture string) ([]byte, error) {
	if architecture != "amd64" && architecture != "arm64" {
		return nil, errors.New("unsupported benchmark architecture")
	}
	return os.ReadFile(filepath.Join("/opt/kubephos/node-bench", architecture))
}

const machineCommand = `set -eu
umask 077
command -v timeout >/dev/null
command -v flock >/dev/null
mkdir -p "$HOME/.cache/kubephos"
exec 9>>"$HOME/.cache/kubephos/node-bench.lock"
flock -n 9 || { printf '{"error":"A VM benchmark is already running."}\n'; exit 1; }
scratch=$(mktemp -d /var/tmp/kubephos-benchmark.XXXXXXXX)
trap 'rm -rf -- "$scratch"' EXIT
trap 'exit 143' HUP INT TERM
cat > "$scratch/node-bench"
chmod 700 "$scratch/node-bench"
timeout --signal=TERM --kill-after=5s 180s "$scratch/node-bench" machine -scratch "$scratch" -seconds 4
`

// RunMachine measures one VM with the same samples and scoring as a single-node
// cluster. No loopback measurement is substituted for an inter-machine network test.
func RunMachine(ctx context.Context, name string, remote RemoteMachine, binary MachineBinary, progress Progress) (Result, error) {
	progress(0, "Checking SSH access")
	platform, err := remote(ctx, "uname -s; uname -m", nil)
	if err != nil {
		return Result{}, failure{"Could not connect to the VM over SSH.", err}
	}
	fields := strings.Fields(platform)
	if len(fields) != 2 || fields[0] != "Linux" {
		return Result{}, errors.New("VM benchmarks require Linux on amd64 or arm64.")
	}
	var architecture string
	switch fields[1] {
	case "x86_64", "amd64":
		architecture = "amd64"
	case "aarch64", "arm64":
		architecture = "arm64"
	default:
		return Result{}, errors.New("VM benchmarks require Linux on amd64 or arm64.")
	}
	executable, err := binary(architecture)
	if err != nil || len(executable) == 0 || len(executable) > 32<<20 {
		return Result{}, failure{"The VM benchmark executable is unavailable in this KubePhos installation.", err}
	}
	phase := phase{5, 95, "Measuring processor, memory and disk", 40 * time.Second}
	phase.report(progress, 0, time.Now())
	type response struct {
		output string
		err    error
	}
	done := make(chan response, 1)
	go func() {
		output, err := remote(ctx, machineCommand, bytes.NewReader(executable))
		done <- response{output, err}
	}()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	started := time.Now()
	for {
		select {
		case <-ctx.Done():
			return Result{}, failure{"The VM benchmark was interrupted or timed out.", ctx.Err()}
		case <-ticker.C:
			phase.report(progress, 0, started)
		case value := <-done:
			if value.err != nil {
				return Result{}, failure{"The VM benchmark could not finish. Check SSH access and free memory and disk space.", value.err}
			}
			var machine Machine
			if err := decode(lastLine([]byte(value.output)), &machine); err != nil {
				return Result{}, failure{"The VM returned an invalid benchmark result.", err}
			}
			if !validMachine(machine) {
				return Result{}, errors.New("The VM returned incomplete benchmark measurements.")
			}
			progress(100, "Done")
			return Summarize([]Node{{Name: name, Machine: machine}}), nil
		}
	}
}
func validMachine(machine Machine) bool {
	if machine.Threads < 1 {
		return false
	}
	for _, value := range []float64{machine.CPUSingleMBps, machine.CPUMultiMBps, machine.MemoryCopyGBps, machine.DiskWriteMBps, machine.DiskRandomWriteIOPS} {
		if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
			return false
		}
	}
	return true
}
