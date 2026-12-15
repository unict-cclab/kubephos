package clusterbenchmark

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

var measuredMachine = Machine{Threads: 4, CPUSingleMBps: 1500, CPUMultiMBps: 6000, MemoryCopyGBps: 10, DiskWriteMBps: 500, DiskRandomWriteIOPS: 5000}

func TestMachineUsesSameMeasurementsAndScoringWithoutLoopbackNetwork(t *testing.T) {
	raw, _ := json.Marshal(measuredMachine)
	var architecture string
	var progress []int
	remote := func(ctx context.Context, command string, input io.Reader) (string, error) {
		if input == nil {
			return "Linux\naarch64", nil
		}
		payload, err := io.ReadAll(input)
		if err != nil {
			t.Fatal(err)
		}
		if string(payload) != "binary" {
			t.Fatal("wrong executable")
		}
		return string(raw), nil
	}
	got, err := RunMachine(context.Background(), "vm-01", remote, func(arch string) ([]byte, error) { architecture = arch; return []byte("binary"), nil }, func(p int, _ string) { progress = append(progress, p) })
	if err != nil {
		t.Fatal(err)
	}
	want := Summarize([]Node{{Name: "vm-01", Machine: measuredMachine}})
	if got.Score != want.Score || got.Score != 50 || architecture != "arm64" || got.Nodes[0].Network != nil || got.Nodes[0].Scores.Network != nil {
		t.Fatalf("unexpected result: %+v %s", got, architecture)
	}
	if progress[0] != 0 || progress[len(progress)-1] != 100 {
		t.Fatal(progress)
	}
}
func TestMachineRejectsUnsupportedPlatformsAndInvalidMeasurements(t *testing.T) {
	for _, tc := range []struct {
		name, platform, output string
		binaryError            bool
	}{
		{"windows", "Windows x86_64", "", false}, {"architecture", "Linux riscv64", "", false},
		{"missing binary", "Linux x86_64", "", true}, {"empty measurements", "Linux x86_64", "{}", false},
		{"invalid output", "Linux x86_64", "not json", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uploaded := false
			remote := func(ctx context.Context, cmd string, input io.Reader) (string, error) {
				if input == nil {
					return tc.platform, nil
				}
				uploaded = true
				return tc.output, nil
			}
			_, err := RunMachine(context.Background(), "vm", remote, func(string) ([]byte, error) {
				if tc.binaryError {
					return nil, errors.New("private path unavailable")
				}
				return []byte("binary"), nil
			}, func(int, string) {})
			if err == nil {
				t.Fatal("invalid benchmark accepted")
			}
			if strings.Contains(err.Error(), "private path") {
				t.Fatal("internal error leaked")
			}
			if (tc.binaryError || tc.platform != "Linux x86_64") && uploaded {
				t.Fatal("unsupported machine modified")
			}
		})
	}
}
func TestMachineCommandCleansTemporaryFilesOnSuccessAndFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[fail], func(t *testing.T) {
			dir := t.TempDir()
			home := t.TempDir()
			raw, _ := json.Marshal(measuredMachine)
			payload := "#!/bin/sh\nprintf '%s\\n' '" + string(raw) + "'\n"
			if fail {
				payload = "#!/bin/sh\nexit 1\n"
			}
			remote := func(ctx context.Context, command string, input io.Reader) (string, error) {
				if input == nil {
					return "Linux\nx86_64", nil
				}
				cmd := exec.CommandContext(ctx, "sh", "-c", strings.ReplaceAll(command, "/var/tmp/", dir+"/"))
				cmd.Env = append(os.Environ(), "HOME="+home)
				cmd.Stdin = input
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			_, err := RunMachine(context.Background(), "vm", remote, func(string) ([]byte, error) { return []byte(payload), nil }, func(int, string) {})
			if (err != nil) != fail {
				t.Fatalf("unexpected result: %v", err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 0 {
				t.Fatalf("temporary files remain: %v %v", entries, err)
			}
		})
	}
}
func TestMachineCancellationIsBounded(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	remote := func(ctx context.Context, cmd string, input io.Reader) (string, error) {
		if input == nil {
			return "Linux x86_64", nil
		}
		cancel()
		<-ctx.Done()
		return "", ctx.Err()
	}
	_, err := RunMachine(ctx, "vm", remote, func(string) ([]byte, error) { return []byte("binary"), nil }, func(int, string) {})
	if err == nil {
		t.Fatal("canceled benchmark completed")
	}
}
