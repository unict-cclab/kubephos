package storage

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
	"kubephos.dev/kubephos/internal/nodeautoscaling"
)

type poolTopology struct {
	Name           string `json:"name"`
	Mode           string `json:"mode"`
	ControlPlanes  int    `json:"controlPlanes"`
	ManagementPool struct {
		Count int `json:"count"`
	} `json:"managementPool"`
	ApplicationPools []struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	} `json:"applicationPools"`
	Members []poolTopology `json:"members"`
}

func maintenancePools(raw json.RawMessage) (map[string]map[string]int, map[string]int, error) {
	var root poolTopology
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, nil, err
	}
	members := []poolTopology{root}
	if root.Mode == "multi" {
		members = root.Members
	}
	pools := map[string]map[string]int{}
	systems := map[string]int{}
	for _, member := range members {
		name := ""
		if root.Mode == "multi" {
			name = member.Name
		}
		pools[name] = map[string]int{}
		systems[name] = member.ControlPlanes + member.ManagementPool.Count
		for _, pool := range member.ApplicationPools {
			pools[name][pool.Name] = pool.Count
		}
	}
	return pools, systems, nil
}
func maintenanceAutoscalers(ctx context.Context, tx pgx.Tx, cluster string) ([]PoolAutoscaler, error) {
	rows, err := tx.Query(ctx, `SELECT `+poolAutoscalerColumns+` FROM pool_autoscalers WHERE cluster_id=$1`, cluster)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (PoolAutoscaler, error) { return scanPoolAutoscaler(row) })
}
func applyPoolMaintenance(ctx context.Context, tx pgx.Tx, cluster string, spec json.RawMessage, changes []PoolAutoscaler, actor string) error {
	existing, err := maintenanceAutoscalers(ctx, tx, cluster)
	if err != nil {
		return err
	}
	if len(existing) == 0 && len(changes) == 0 {
		return nil
	}
	pools, systems, err := maintenancePools(spec)
	if err != nil {
		return err
	}
	for _, value := range existing {
		if pools[value.Member][value.Pool] > 0 {
			continue
		}
		if _, err = tx.Exec(ctx, `UPDATE pool_autoscalers SET enabled=false,policy_id=NULL,status='disabled',message='Application pool no longer exists.',revision=revision+1,lease_id='',lease_until=NULL,next_check_at=now() WHERE id=$1`, value.ID); err != nil {
			return err
		}
	}
	// Temporarily release the changed reservations inside this transaction so a
	// valid redistribution of maxima does not depend on the order of the edits.
	seen := map[[2]string]bool{}
	for _, value := range changes {
		key := [2]string{value.Member, value.Pool}
		if seen[key] || pools[value.Member][value.Pool] == 0 {
			return &nodeautoscaling.InvalidSettings{Message: "Select each existing application pool once."}
		}
		seen[key] = true
		if _, err = tx.Exec(ctx, `UPDATE pool_autoscalers SET enabled=false WHERE cluster_id=$1 AND member=$2 AND pool=$3`, cluster, value.Member, value.Pool); err != nil {
			return err
		}
	}
	for _, value := range changes {
		value.ClusterID = cluster
		if err = savePoolAutoscalerTx(ctx, tx, value, actor); err != nil {
			return err
		}
	}
	saved, err := maintenanceAutoscalers(ctx, tx, cluster)
	if err != nil {
		return err
	}
	totals := map[string]int{}
	for member, values := range pools {
		totals[member] = systems[member]
		for _, count := range values {
			totals[member] += count
		}
	}
	for _, value := range saved {
		if !value.Enabled {
			continue
		}
		count := pools[value.Member][value.Pool]
		if err = value.Settings.Validate(count); err != nil {
			return &nodeautoscaling.InvalidSettings{Message: err.Error()}
		}
		totals[value.Member] += value.MaxNodes - count
	}
	for _, total := range totals {
		if total > 12 {
			return &nodeautoscaling.InvalidSettings{Message: "Pool maxima exceed the cluster limit of 12 nodes."}
		}
	}
	return nil
}
