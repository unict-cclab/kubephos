package storage

import (
	"context"
	"encoding/json"
	"time"
)

// Overview reads only counters and the recent activity fields. It deliberately
// does not hydrate variants, trials, pipeline stages or configuration snapshots.
type Overview struct {
	ConfigurationCount   int                     `json:"configurationCount"`
	RecentConfigurations []OverviewConfiguration `json:"recentConfigurations"`
	ActiveExperiments    int                     `json:"activeExperiments"`
	CompletedExperiments int                     `json:"completedExperiments"`
	RecentExperiments    []OverviewExperiment    `json:"recentExperiments"`
}
type OverviewExperiment struct {
	ID          string    `json:"id"`
	OwnerUserID string    `json:"ownerUserId"`
	Name        string    `json:"name"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

type OverviewConfiguration struct {
	ID          string          `json:"id"`
	OwnerUserID string          `json:"ownerUserId"`
	Name        string          `json:"name"`
	Validation  json.RawMessage `json:"validation"`
	CreatedAt   time.Time       `json:"createdAt"`
	UpdatedAt   time.Time       `json:"updatedAt"`
}

func (s *Store) GetOverview(ctx context.Context, viewer string) (Overview, error) {
	var value Overview
	var recent json.RawMessage
	err := s.pool.QueryRow(ctx, `
 WITH visible AS MATERIALIZED (
  SELECT id,owner_user_id,name,status,created_at,updated_at FROM experiments e
  WHERE $1='' OR can_view_experiment($1,e.id)
 )
 SELECT count(*) FILTER(WHERE status IN ('queued','running','initializing','initialized')),
        count(*) FILTER(WHERE status='succeeded'),
        COALESCE((SELECT jsonb_agg(jsonb_build_object('id',id,'ownerUserId',owner_user_id,'name',name,'status',status,'createdAt',created_at,'updatedAt',updated_at) ORDER BY updated_at DESC,id DESC)
          FROM (SELECT * FROM visible WHERE $1='' OR owner_user_id=$1 ORDER BY updated_at DESC,id DESC LIMIT 6) recent),'[]'::jsonb)
 FROM visible`, viewer).Scan(&value.ActiveExperiments, &value.CompletedExperiments, &recent)
	if err != nil {
		return value, err
	}
	if err = json.Unmarshal(recent, &value.RecentExperiments); err != nil {
		return value, err
	}
	err = s.pool.QueryRow(ctx, `
 WITH visible AS MATERIALIZED (
  SELECT id,owner_user_id,name,validation,created_at,updated_at FROM experiment_configurations c
  WHERE $1='' OR can_view_configuration($1,c.id)
 )
 SELECT count(*),COALESCE((SELECT jsonb_agg(jsonb_build_object('id',id,'ownerUserId',owner_user_id,'name',name,'validation',validation,'createdAt',created_at,'updatedAt',updated_at) ORDER BY updated_at DESC,id DESC)
 FROM (SELECT * FROM visible WHERE $1='' OR owner_user_id=$1 ORDER BY updated_at DESC,id DESC LIMIT 6) recent),'[]'::jsonb) FROM visible`, viewer).Scan(&value.ConfigurationCount, &recent)
	if err != nil {
		return value, err
	}
	err = json.Unmarshal(recent, &value.RecentConfigurations)
	return value, err
}
