package networkinjection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"kubephos.dev/kubephos/internal/id"
)

const topologyLeaseName = "kubephos-network-topology"

type topologyLease struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name            string `json:"name"`
		Namespace       string `json:"namespace"`
		ResourceVersion string `json:"resourceVersion,omitempty"`
	} `json:"metadata"`
	Spec struct {
		Holder   string    `json:"holderIdentity"`
		Duration int       `json:"leaseDurationSeconds"`
		Renew    time.Time `json:"renewTime"`
	} `json:"spec"`
}

// LockTopology serializes network installation/cleanup and automated node
// reconciliation. The Kubernetes lease also covers independent worker processes.
// Loss of the lease cancels the returned context before further effects.
func LockTopology(ctx context.Context, run func(context.Context, []byte, ...string) (string, error)) (context.Context, func(), error) {
	holder := id.New("topology")
	var lease topologyLease
	for {
		raw, err := run(ctx, nil, "get", "lease", topologyLeaseName, "-n", "kube-system", "--ignore-not-found", "-o", "json")
		if err != nil {
			return nil, nil, fmt.Errorf("read network topology lease: %w", err)
		}
		lease = topologyLease{APIVersion: "coordination.k8s.io/v1", Kind: "Lease"}
		lease.Metadata.Name = topologyLeaseName
		lease.Metadata.Namespace = "kube-system"
		action := "create"
		if raw != "" {
			if json.Unmarshal([]byte(raw), &lease) != nil {
				return nil, nil, errors.New("Invalid network topology lease.")
			}
			if lease.Spec.Holder != "" && time.Since(lease.Spec.Renew) < time.Duration(lease.Spec.Duration)*time.Second {
				select {
				case <-ctx.Done():
					return nil, nil, ctx.Err()
				case <-time.After(time.Second):
					continue
				}
			}
			action = "replace"
		}
		lease.Spec.Holder = holder
		lease.Spec.Duration = 60
		lease.Spec.Renew = time.Now().UTC()
		data, _ := json.Marshal(lease)
		if _, err = run(ctx, data, action, "-f", "-"); err == nil {
			break
		}
		// Re-read after an optimistic create/replace race, but stop on persistent errors.
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(time.Second):
		}
		raw, e := run(ctx, nil, "get", "lease", topologyLeaseName, "-n", "kube-system", "-o", "json")
		var current topologyLease
		if e != nil || json.Unmarshal([]byte(raw), &current) != nil || current.Spec.Holder == "" {
			return nil, nil, fmt.Errorf("acquire network topology lease: %w", err)
		}
		if current.Spec.Holder == holder {
			break
		} // the write succeeded despite a lost response
		if current.Metadata.ResourceVersion == lease.Metadata.ResourceVersion {
			return nil, nil, fmt.Errorf("acquire network topology lease: %w", err)
		}
	}
	locked, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-locked.Done():
				return
			case <-ticker.C:
				renew, c := context.WithTimeout(locked, 10*time.Second)
				if err := updateTopologyLease(renew, run, holder, false); err != nil {
					c()
					cancel()
					return
				}
				c()
			}
		}
	}()
	release := func() {
		cancel()
		<-done
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stop()
		_ = updateTopologyLease(cleanup, run, holder, true)
	}
	return locked, release, nil
}
func updateTopologyLease(ctx context.Context, run func(context.Context, []byte, ...string) (string, error), holder string, release bool) error {
	raw, err := run(ctx, nil, "get", "lease", topologyLeaseName, "-n", "kube-system", "-o", "json")
	if err != nil {
		return err
	}
	var lease topologyLease
	if json.Unmarshal([]byte(raw), &lease) != nil || lease.Spec.Holder != holder {
		return errors.New("Network topology lease ownership changed.")
	}
	lease.Spec.Renew = time.Now().UTC()
	if release {
		lease.Spec.Holder = ""
	}
	data, _ := json.Marshal(lease)
	_, err = run(ctx, data, "replace", "-f", "-")
	return err
}
