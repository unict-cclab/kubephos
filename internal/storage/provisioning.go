package storage

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// LockProvisioning serializes allocation checks through persistence, across app instances.
// A dedicated connection avoids holding a pooled connection while validation uses the pool.
func (s *Store) LockProvisioning(ctx context.Context, connectionID string) (func(), error) {
	conn, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig.Copy())
	if err != nil {
		return nil, err
	}
	var locked bool
	err = conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1,0))`, "provisioning:"+connectionID).Scan(&locked)
	if err != nil || !locked {
		conn.Close(ctx)
		if err != nil {
			return nil, err
		}
		return nil, ErrConflict
	}
	return func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn.Close(cleanup)
	}, nil
}

type ProvisioningClaim struct {
	Kind         string
	ConnectionID string
	Spec         json.RawMessage
}

// ProvisioningClaims returns the resources that may hold VM IDs or addresses on
// a connection: those created on it and multi cluster environments with a
// member placed on it.
func (s *Store) ProvisioningClaims(ctx context.Context, connectionID string) ([]ProvisioningClaim, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT kind, COALESCE(connection_id, ''), spec FROM managed_resources
		WHERE deleted_at IS NULL AND (connection_id=$1 OR kind='kubernetes-cluster' AND spec->>'mode'='multi'
		  AND jsonb_typeof(spec->'members')='array'
		  AND EXISTS(SELECT 1 FROM jsonb_array_elements(spec->'members') member WHERE member->>'connectionId'=$1))
		ORDER BY created_at DESC`, connectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ProvisioningClaim{}
	for rows.Next() {
		var claim ProvisioningClaim
		if err := rows.Scan(&claim.Kind, &claim.ConnectionID, &claim.Spec); err != nil {
			return nil, err
		}
		result = append(result, claim)
	}
	return result, rows.Err()
}
