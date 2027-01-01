package storage

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/id"
	"kubephos.dev/kubephos/internal/nodeautoscaling"
)

const policySelect = `SELECT p.id,p.name,p.kind,p.image,p.parameters,coalesce(c.username,''),coalesce(u.username,''),p.created_at,p.updated_at FROM cluster_autoscaler_policies p LEFT JOIN users c ON c.id=p.created_by LEFT JOIN users u ON u.id=p.updated_by`

func scanNodePolicy(row pgx.Row) (nodeautoscaling.Policy, error) {
	var p nodeautoscaling.Policy
	err := row.Scan(&p.ID, &p.Name, &p.Kind, &p.Image, &p.Parameters, &p.CreatedBy, &p.ModifiedBy, &p.CreatedAt, &p.UpdatedAt)
	return p, err
}
func (s *Store) ListClusterAutoscalers(ctx context.Context) ([]nodeautoscaling.Policy, error) {
	rows, err := s.pool.Query(ctx, policySelect+` WHERE p.id<>$1 ORDER BY lower(p.name),p.id`, nodeautoscaling.DefaultPolicyID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (nodeautoscaling.Policy, error) { return scanNodePolicy(row) })
}
func (s *Store) GetClusterAutoscaler(ctx context.Context, policy string) (nodeautoscaling.Policy, error) {
	if policy == nodeautoscaling.DefaultPolicyID {
		return nodeautoscaling.DefaultPolicy(), nil
	}
	p, err := scanNodePolicy(s.pool.QueryRow(ctx, policySelect+` WHERE p.id=$1`, policy))
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return p, err
}
func (s *Store) SaveClusterAutoscaler(ctx context.Context, p nodeautoscaling.Policy, actor string, create bool) error {
	if p.ID == nodeautoscaling.DefaultPolicyID {
		return ErrConflict
	}
	if err := p.Validate(); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if !create {
		var found string
		if err = tx.QueryRow(ctx, `SELECT id FROM cluster_autoscaler_policies WHERE id=$1 FOR UPDATE`, p.ID).Scan(&found); errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		var used bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pool_autoscalers WHERE policy_id=$1 AND enabled)`, p.ID).Scan(&used); err != nil {
			return err
		}
		if used {
			return ErrConflict
		}
		_, err = tx.Exec(ctx, `UPDATE cluster_autoscaler_policies SET name=$2,kind=$3,image=$4,parameters=$5,updated_by=$6,updated_at=now() WHERE id=$1`, p.ID, p.Name, p.Kind, p.Image, p.Parameters, actor)
	} else {
		_, err = tx.Exec(ctx, `INSERT INTO cluster_autoscaler_policies(id,name,kind,image,parameters,created_by,updated_by) VALUES($1,$2,$3,$4,$5,$6,$6)`, p.ID, p.Name, p.Kind, p.Image, p.Parameters, actor)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) DeleteClusterAutoscaler(ctx context.Context, policy string) error {
	if policy == nodeautoscaling.DefaultPolicyID {
		return ErrConflict
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var found string
	if err = tx.QueryRow(ctx, `SELECT id FROM cluster_autoscaler_policies WHERE id=$1 FOR UPDATE`, policy).Scan(&found); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM pool_autoscalers a USING managed_resources r WHERE a.cluster_id=r.id AND a.policy_id=$1 AND r.deleted_at IS NOT NULL`, policy); err != nil {
		return err
	}
	result, err := tx.Exec(ctx, `DELETE FROM cluster_autoscaler_policies WHERE id=$1 AND NOT EXISTS(SELECT 1 FROM pool_autoscalers WHERE policy_id=$1)`, policy)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return ErrConflict
	}
	return tx.Commit(ctx)
}

type PoolAutoscaler struct {
	nodeautoscaling.Settings
	ID            string     `json:"id"`
	ClusterID     string     `json:"clusterId"`
	Status        string     `json:"status"`
	Message       string     `json:"message"`
	LastScaledAt  *time.Time `json:"lastScaledAt,omitempty"`
	UpdatedAt     time.Time  `json:"updatedAt"`
	LeaseID       string     `json:"-"`
	CordonedNode  string     `json:"-"`
	CordonedOwner string     `json:"-"`
}

const poolAutoscalerColumns = `id,cluster_id,member,pool,enabled,coalesce(policy_id,''),min_nodes,max_nodes,interval_seconds,cooldown_seconds,parameters,revision,status,message,last_scaled_at,updated_at,lease_id,cordoned_node,cordoned_owner`

func scanPoolAutoscaler(row pgx.Row) (PoolAutoscaler, error) {
	var a PoolAutoscaler
	err := row.Scan(&a.ID, &a.ClusterID, &a.Member, &a.Pool, &a.Enabled, &a.PolicyID, &a.MinNodes, &a.MaxNodes, &a.IntervalSeconds, &a.CooldownSeconds, &a.Parameters, &a.Revision, &a.Status, &a.Message, &a.LastScaledAt, &a.UpdatedAt, &a.LeaseID, &a.CordonedNode, &a.CordonedOwner)
	return a, err
}
func (s *Store) ListPoolAutoscalers(ctx context.Context, cluster string) ([]PoolAutoscaler, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+poolAutoscalerColumns+` FROM pool_autoscalers WHERE cluster_id=$1 ORDER BY member,pool`, cluster)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (PoolAutoscaler, error) { return scanPoolAutoscaler(row) })
}

// SavePoolAutoscaler locks the resource, validates the pool against its live spec, and
// keeps a claimed evaluation from applying a decision made before these settings.
func (s *Store) SavePoolAutoscaler(ctx context.Context, a PoolAutoscaler, actor string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = savePoolAutoscalerTx(ctx, tx, a, actor); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func savePoolAutoscalerTx(ctx context.Context, tx pgx.Tx, a PoolAutoscaler, actor string) error {
	var err error
	var raw json.RawMessage
	if err = tx.QueryRow(ctx, `SELECT spec FROM managed_resources WHERE id=$1 AND kind='kubernetes-cluster' AND deleted_at IS NULL AND deletion_operation_id IS NULL AND deletion_pipeline_run_id IS NULL FOR UPDATE`, a.ClusterID).Scan(&raw); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	var root struct {
		Name             string
		Mode             string
		Members          []json.RawMessage
		ApplicationPools []struct {
			Name  string
			Count int
		}
	}
	if json.Unmarshal(raw, &root) != nil {
		return ErrConflict
	}
	pools := root.ApplicationPools
	if root.Mode == "multi" {
		pools = nil
		for _, member := range root.Members {
			var m struct {
				Name             string
				ApplicationPools []struct {
					Name  string
					Count int
				}
			}
			if json.Unmarshal(member, &m) == nil && m.Name == a.Member {
				pools = m.ApplicationPools
				break
			}
		}
	} else if a.Member != "" {
		return ErrConflict
	}
	count := 0
	for _, p := range pools {
		if p.Name == a.Pool {
			count = p.Count
		}
	}
	if count == 0 {
		return ErrConflict
	}
	if err = a.Settings.Validate(count); err != nil {
		return &nodeautoscaling.InvalidSettings{Message: err.Error()}
	}
	// Reserve enough room for every configured maximum, including fixed system nodes.
	totalMax := 0
	for _, p := range pools {
		maximum := p.Count
		if p.Name == a.Pool {
			if a.Enabled {
				maximum = a.MaxNodes
			}
		} else {
			var n int
			e := tx.QueryRow(ctx, `SELECT max_nodes FROM pool_autoscalers WHERE cluster_id=$1 AND member=$2 AND pool=$3 AND enabled`, a.ClusterID, a.Member, p.Name).Scan(&n)
			if e == nil {
				maximum = n
			} else if !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
		}
		totalMax += maximum
	}
	var topology map[string]any
	_ = json.Unmarshal(raw, &topology)
	if root.Mode == "multi" {
		for _, member := range root.Members {
			var m map[string]any
			_ = json.Unmarshal(member, &m)
			if m["name"] == a.Member {
				topology = m
				break
			}
		}
	}
	system := intNumber(topology["controlPlanes"])
	if m, ok := topology["managementPool"].(map[string]any); ok {
		system += intNumber(m["count"])
	}
	if totalMax+system > 12 {
		return &nodeautoscaling.InvalidSettings{Message: "Pool maxima exceed the cluster limit of 12 nodes."}
	}
	// The FK row is materialized only on an explicit pool save. Listing the
	// catalog or opening a cluster never activates a policy or creates settings.
	if a.PolicyID == nodeautoscaling.DefaultPolicyID {
		policy := nodeautoscaling.DefaultPolicy()
		if _, err = tx.Exec(ctx, `INSERT INTO cluster_autoscaler_policies(id,name,kind,parameters) VALUES($1,$2,$3,$4) ON CONFLICT(id) DO NOTHING`, policy.ID, policy.Name, policy.Kind, policy.Parameters); err != nil {
			return err
		}
	}
	if a.Enabled {
		var policy string
		if err = tx.QueryRow(ctx, `SELECT id FROM cluster_autoscaler_policies WHERE id=$1 FOR SHARE`, a.PolicyID).Scan(&policy); errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		} else if err != nil {
			return err
		}
	}
	a.ID = id.New("nasc")
	result, err := tx.Exec(ctx, `INSERT INTO pool_autoscalers(id,cluster_id,member,pool,enabled,policy_id,min_nodes,max_nodes,interval_seconds,cooldown_seconds,parameters,updated_by)
 VALUES($1,$2,$3,$4,$5,NULLIF($6,''),$7,$8,$9,$10,$11,$12)
 ON CONFLICT(cluster_id,member,pool) DO UPDATE SET enabled=excluded.enabled,policy_id=excluded.policy_id,min_nodes=excluded.min_nodes,max_nodes=excluded.max_nodes,interval_seconds=excluded.interval_seconds,cooldown_seconds=excluded.cooldown_seconds,parameters=excluded.parameters,updated_by=excluded.updated_by,updated_at=now(),revision=pool_autoscalers.revision+1,next_check_at=now(),status='idle',message='',lease_id='',lease_until=NULL,empty_since=NULL WHERE pool_autoscalers.revision=$13`, a.ID, a.ClusterID, a.Member, a.Pool, a.Enabled, a.PolicyID, a.MinNodes, a.MaxNodes, a.IntervalSeconds, a.CooldownSeconds, a.Parameters, actor, a.Revision)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return ErrConflict
	}
	return nil
}
func intNumber(v any) int { n, _ := v.(float64); return int(n) }
func (s *Store) ClaimPoolAutoscaler(ctx context.Context, lease string) (PoolAutoscaler, error) {
	a, err := scanPoolAutoscaler(s.pool.QueryRow(ctx, `UPDATE pool_autoscalers SET status='evaluating',message='',lease_id=$1,lease_until=now()+interval '5 minutes',next_check_at=now()+interval_seconds*interval '1 second' WHERE id=(SELECT a.id FROM pool_autoscalers a JOIN managed_resources r ON r.id=a.cluster_id WHERE (a.enabled OR a.cordoned_node<>'') AND a.next_check_at<=now() AND (a.lease_until IS NULL OR a.lease_until<now()) AND r.deleted_at IS NULL AND r.deletion_pipeline_run_id IS NULL AND r.deletion_operation_id IS NULL ORDER BY a.next_check_at LIMIT 1 FOR UPDATE OF a SKIP LOCKED) RETURNING `+poolAutoscalerColumns, lease))
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return a, err
}
func (s *Store) FinishPoolAutoscaler(ctx context.Context, a PoolAutoscaler, status, message string) error {
	_, err := s.pool.Exec(ctx, `UPDATE pool_autoscalers SET lease_until=NULL,lease_id='',status=$3,message=$4 WHERE id=$1 AND lease_id=$2`, a.ID, a.LeaseID, status, message)
	return err
}

// Pool scaling can run alongside experiment pipelines, but never alongside
// benchmarks, unrelated cluster operations, or another infrastructure lifecycle.
const poolScalingBusyQuery = `
 SELECT EXISTS (
  SELECT 1 FROM pipeline_runs r WHERE r.cluster_resource_id=$1 AND r.status IN ($2,$3)
  AND NOT EXISTS (SELECT 1 FROM experiment_trials t WHERE t.pipeline_run_id=r.id)
 ) OR EXISTS (
  SELECT 1 FROM managed_resources m
  LEFT JOIN pipeline_runs r ON r.id=COALESCE(m.recreation_pipeline_run_id,m.pipeline_run_id)
  WHERE m.id=$1 AND (m.deleted_at IS NOT NULL OR m.deletion_pipeline_run_id IS NOT NULL
   OR m.deletion_operation_id IS NOT NULL OR r.status IN ($2,$3))
 ) OR EXISTS (
  SELECT 1 FROM cluster_benchmarks WHERE cluster_resource_id=$1 AND status='running'
 )`

func (s *Store) PoolAutoscalingAvailable(ctx context.Context, cluster string) (bool, error) {
	var busy bool
	err := s.pool.QueryRow(ctx, poolScalingBusyQuery, cluster, "queued", "running").Scan(&busy)
	return !busy, err
}

type PoolScalingEvent struct {
	ID            string    `json:"id"`
	Pool          string    `json:"pool"`
	Member        string    `json:"member"`
	PreviousNodes int       `json:"previousNodes"`
	DesiredNodes  int       `json:"desiredNodes"`
	Reason        string    `json:"reason"`
	Status        string    `json:"status"`
	PipelineRunID string    `json:"pipelineRunId"`
	CreatedAt     time.Time `json:"createdAt"`
}

func (s *Store) PoolScalingHistory(ctx context.Context, cluster string) ([]PoolScalingEvent, error) {
	rows, err := s.pool.Query(ctx, `SELECT e.id,a.pool,a.member,e.previous_nodes,e.desired_nodes,e.reason,coalesce(r.status,'unavailable'),coalesce(e.pipeline_run_id,''),e.created_at FROM pool_scaling_events e JOIN pool_autoscalers a ON a.id=e.autoscaler_id LEFT JOIN pipeline_runs r ON r.id=e.pipeline_run_id WHERE a.cluster_id=$1 ORDER BY e.created_at DESC LIMIT 50`, cluster)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (PoolScalingEvent, error) {
		var e PoolScalingEvent
		err := row.Scan(&e.ID, &e.Pool, &e.Member, &e.PreviousNodes, &e.DesiredNodes, &e.Reason, &e.Status, &e.PipelineRunID, &e.CreatedAt)
		return e, err
	})
}

type PoolScaleGuard struct {
	ExpectedSpec      json.RawMessage
	Autoscaler        PoolAutoscaler
	Previous, Desired int
	Reason            string
}

func (s *Store) CreatePoolScaling(ctx context.Context, resourceID, expectedRunID string, spec json.RawMessage, pipeline domain.Pipeline, run domain.PipelineRun, reused []string, guard PoolScaleGuard) error {
	if guard.Previous < 1 || guard.Desired < 1 || guard.Previous == guard.Desired || guard.Desired > guard.Previous+1 || guard.Desired < guard.Previous-1 {
		return ErrConflict
	}
	return s.createManagedResourceRecreationWithDependencies(ctx, clusterKinds, resourceID, expectedRunID, spec, pipeline, run, false, sameStages(reused), nil, nil, guard)
}

func (s *Store) ObservePoolScaleDown(ctx context.Context, a PoolAutoscaler, empty bool) (bool, error) {
	var stable bool
	err := s.pool.QueryRow(ctx, `UPDATE pool_autoscalers SET empty_since=CASE WHEN $3 THEN coalesce(empty_since,now()) ELSE NULL END WHERE id=$1 AND lease_id=$2 RETURNING empty_since IS NOT NULL AND empty_since<=now()-cooldown_seconds*interval '1 second'`, a.ID, a.LeaseID, empty).Scan(&stable)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrConflict
	}
	return stable, err
}
func (s *Store) CleanupPoolScalingEvents(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM pool_scaling_events WHERE created_at<now()-interval '30 days'; DELETE FROM pool_autoscalers a USING managed_resources r WHERE a.cluster_id=r.id AND r.deleted_at IS NOT NULL`)
	return err
}

// RetirePoolAutoscaler releases catalog references when a member or pool was removed.
// History stays available until its normal retention deadline.
func (s *Store) RetirePoolAutoscaler(ctx context.Context, a PoolAutoscaler) error {
	_, err := s.pool.Exec(ctx, `UPDATE pool_autoscalers SET enabled=false,policy_id=NULL,status='disabled',message='Application pool no longer exists.',lease_id='',lease_until=NULL WHERE id=$1 AND lease_id=$2`, a.ID, a.LeaseID)
	return err
}

func (s *Store) ReserveAutoscalingNode(ctx context.Context, a PoolAutoscaler, node string) error {
	result, err := s.pool.Exec(ctx, `UPDATE pool_autoscalers SET cordoned_node=$3,cordoned_owner=$2 WHERE id=$1 AND lease_id=$2 AND revision=$4 AND enabled AND lease_until>now()`, a.ID, a.LeaseID, node, a.Revision)
	if err == nil && result.RowsAffected() == 0 {
		return ErrConflict
	}
	return err
}
func (s *Store) ReleaseAutoscalingNode(ctx context.Context, a PoolAutoscaler, node string) error {
	owner := a.CordonedOwner
	if owner == "" {
		owner = a.LeaseID
	}
	_, err := s.pool.Exec(ctx, `UPDATE pool_autoscalers SET cordoned_node='',cordoned_owner='' WHERE id=$1 AND cordoned_node=$2 AND cordoned_owner=$3`, a.ID, node, owner)
	return err
}
