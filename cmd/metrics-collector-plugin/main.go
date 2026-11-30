package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/pluginio"
	metricscollector "kubephos.dev/kubephos/plugins/metrics-collector/runtime"
)

// A verify request carries the collected dataset back, so it may be as large as
// the plugin's own output, plus the step it belongs to.
const requestLimit = pluginio.MaxOutputBytes + 16<<20

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) != 2 {
		return errors.New("one protocol command is required")
	}
	payload, err := pluginio.ReadRequest(os.Stdin, requestLimit)
	if err != nil {
		return err
	}
	var invocation metricscollector.Invocation
	if err := json.Unmarshal(payload, &invocation); err != nil {
		return err
	}
	plugin := metricscollector.Plugin{}
	log := func(_ string, message string) error {
		fmt.Fprintln(os.Stderr, message)
		return nil
	}
	var output any
	switch os.Args[1] {
	case "describe":
		output = plugin.Manifest()
	case "validate":
		output = plugin.Validate(context.Background(), invocation)
	case "plan":
		output, err = plugin.Plan(context.Background(), invocation.Input)
	case "precheck":
		var request stepRequest
		err = json.Unmarshal(invocation.Input, &request)
		if err == nil {
			output, err = plugin.Precheck(context.Background(), request.Step, log)
		}
	case "execute":
		var request stepRequest
		err = json.Unmarshal(invocation.Input, &request)
		if err == nil {
			output, err = plugin.Execute(context.Background(), request.Step, log)
		}
	case "verify":
		var request verifyRequest
		err = json.Unmarshal(invocation.Input, &request)
		if err == nil {
			output, err = plugin.Verify(context.Background(), request.Step, request.Result, log)
		}
	case "cleanup":
		var request verifyRequest
		err = json.Unmarshal(invocation.Input, &request)
		if err == nil {
			err = plugin.Cleanup(context.Background(), request.Step, request.Result, log)
			output = map[string]string{"status": "completed"}
		}
	case "status":
		output = map[string]string{"status": "idle"}
	case "cancel":
		output = map[string]string{"status": "accepted"}
	default:
		return fmt.Errorf("unsupported command %q", os.Args[1])
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(output)
}

type stepRequest struct {
	Step domain.PlanStep `json:"step"`
}

type verifyRequest struct {
	Step   domain.PlanStep `json:"step"`
	Result json.RawMessage `json:"result"`
}
