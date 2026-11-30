package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/pluginio"
	proxmoxvm "kubephos.dev/kubephos/plugins/proxmox-vm/runtime"
)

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
	payload, err := pluginio.ReadRequest(os.Stdin, 2<<20)
	if err != nil {
		return err
	}
	var invocation proxmoxvm.Invocation
	if err := json.Unmarshal(payload, &invocation); err != nil {
		return err
	}
	plugin := proxmoxvm.TopologyPlugin{}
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
		output, err = plugin.Plan(context.Background(), invocation)
	case "precheck":
		var request stepRequest
		err = json.Unmarshal(invocation.Input, &request)
		if err == nil {
			output, err = plugin.Precheck(context.Background(), request.Step, invocation.Secrets, invocation.Connections, log)
		}
	case "execute":
		var request stepRequest
		err = json.Unmarshal(invocation.Input, &request)
		if err == nil {
			output, err = plugin.Execute(context.Background(), request.Step, invocation.Secrets, invocation.Connections, log)
		}
	case "verify":
		var request verifyRequest
		err = json.Unmarshal(invocation.Input, &request)
		if err == nil {
			output, err = plugin.Verify(context.Background(), request.Step, request.Result, invocation.Secrets, invocation.Connections, log)
		}
	case "cleanup":
		var request verifyRequest
		err = json.Unmarshal(invocation.Input, &request)
		if err == nil {
			err = plugin.Cleanup(context.Background(), request.Step, request.Result, invocation.Secrets, invocation.Connections, log)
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
