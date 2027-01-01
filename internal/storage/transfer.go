package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"kubephos.dev/kubephos/internal/transfer"
	"kubephos.dev/kubephos/migrations"
)

// The order follows foreign keys. The run/cluster cycle is restored after
// both records exist; suite membership is rebuilt by its trigger.
var transferTables = []string{"workspaces", "credentials", "provider_connections", "catalog_applications", "catalog_models", "catalog_application_previews", "plugin_packages", "operations", "operation_steps", "artifacts", "pipelines", "pipeline_runs", "pipeline_run_stages", "managed_resources", "managed_resource_dependencies", "strategy_catalog", "infrastructure_resources", "plugin_runtime_profiles", "plugin_runtime_registries", "experiment_configurations", "cluster_autoscaler_policies", "pool_autoscalers", "audit_events"}
var transferRoots = []string{"workspaces", "credentials", "provider_connections", "catalog_applications", "catalog_models", "catalog_application_previews", "plugin_packages", "managed_resources", "managed_resource_dependencies", "strategy_catalog", "infrastructure_resources", "plugin_runtime_profiles", "plugin_runtime_registries", "experiment_configurations", "cluster_autoscaler_policies", "pool_autoscalers"}
var transferReference = regexp.MustCompile(`"((?:op|art|pipe|run)_[a-f0-9]{24})"`)
var ErrTransferBusy = errors.New("finish queued or running experiments and infrastructure operations before transferring state")
var ErrTransferTarget = errors.New("import requires a fresh installation without infrastructure, credentials, configurations or experiments")
var ErrTransferSchema = errors.New("the archive comes from a newer or different KubePhos release; update this instance to that release or a later one before importing")
var ErrTransferUpgrade = errors.New("the archive comes from an older KubePhos release and could not be brought up to date with this one")

// transferMigrations lists the changesets this database ran, in order, as id:checksum.
func transferMigrations(ctx context.Context, tx pgx.Tx) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT id || ':' || coalesce(md5sum,'') FROM databasechangelog ORDER BY orderexecuted`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// schemaHash identifies a list of changesets; an archive records the one it was exported with.
func schemaHash(changesets []string) string {
	sum := sha256.Sum256([]byte(strings.Join(changesets, ",")))
	return hex.EncodeToString(sum[:])
}

// archiveChangesets returns how many of this database's changesets the archive was exported
// with: all of them for the same release, fewer for an older one.
func archiveChangesets(applied []string, schema string) (int, error) {
	for count := len(applied); count >= 0; count-- {
		if schemaHash(applied[:count]) == schema {
			return count, nil
		}
	}
	return 0, ErrTransferSchema
}

// upgradeState brings an archive from an older release up to this one, in a transaction
// that is never committed: it rebuilds the archive's schema in a scratch schema, loads the
// archive, runs the changesets the older release lacked, and reads the rows back. Data
// changes in those changesets apply to the archive exactly as they did to this database.
func (s *Store) upgradeState(ctx context.Context, state *transfer.State) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	applied, err := transferMigrations(ctx, tx)
	if err != nil {
		return err
	}
	count, err := archiveChangesets(applied, state.Schema)
	if err != nil || count == len(applied) {
		return err
	}
	if _, err = tx.Exec(ctx, `CREATE SCHEMA kubephos_archive_upgrade; SET LOCAL search_path TO kubephos_archive_upgrade`); err != nil {
		return err
	}
	run := func(changesets []string) error {
		for _, changeset := range changesets {
			statements, err := migrations.SQL(changeset[:strings.LastIndex(changeset, ":")])
			if err != nil {
				return ErrTransferUpgrade
			}
			if _, err = tx.Exec(ctx, statements); err != nil {
				return ErrTransferUpgrade
			}
		}
		return nil
	}
	if err = run(applied[:count]); err != nil {
		return err
	}
	if err = insertStateRows(ctx, tx, state); err != nil {
		return ErrTransferUpgrade
	}
	if err = run(applied[count:]); err != nil {
		return err
	}
	for _, table := range transferTables {
		if state.Tables[table], err = transferRows(ctx, tx, table, ""); err != nil {
			return ErrTransferUpgrade
		}
	}
	state.Schema = schemaHash(applied)
	return nil
}
func transferIdle(ctx context.Context, tx pgx.Tx) error {
	var active bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM operations WHERE status IN ('queued','prechecking','running','verifying')) OR EXISTS(SELECT 1 FROM pipeline_runs WHERE status IN ('queued','running')) OR EXISTS(SELECT 1 FROM experiments WHERE status IN ('queued','initializing','initialized','running')) OR EXISTS(SELECT 1 FROM plugin_import_jobs WHERE status IN ('queued','inspecting','validating','activating')) OR EXISTS(SELECT 1 FROM pool_autoscalers WHERE lease_until>now() OR cordoned_node<>'')`).Scan(&active)
	if err != nil {
		return err
	}
	if active {
		return ErrTransferBusy
	}
	return nil
}
func transferRows(ctx context.Context, tx pgx.Tx, table, where string, args ...any) ([]transfer.Row, error) {
	rows, err := tx.Query(ctx, `SELECT to_jsonb(t) FROM `+pgx.Identifier{table}.Sanitize()+` t `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []transfer.Row{}
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row transfer.Row
		if err = json.Unmarshal(raw, &row); err != nil {
			return nil, err
		}
		if table == "provider_connections" || table == "managed_resources" {
			transfer.Set(row, "connectivity", nil)
			transfer.Set(row, "connectivity_failures", 0)
			transfer.Set(row, "connectivity_next_check_at", time.Now().UTC())
			transfer.Set(row, "connectivity_lease_id", nil)
		}
		result = append(result, row)
	}
	return result, rows.Err()
}
func (s *Store) ExportState(ctx context.Context) (*transfer.State, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err = transferIdle(ctx, tx); err != nil {
		return nil, err
	}
	state := &transfer.State{Format: 1, CreatedAt: time.Now().UTC(), Tables: map[string][]transfer.Row{}, Credentials: map[string][]byte{}, Objects: map[string][]byte{}}
	changesets, err := transferMigrations(ctx, tx)
	if err != nil {
		return nil, err
	}
	state.Schema = schemaHash(changesets)
	for _, table := range transferTables {
		state.Tables[table] = []transfer.Row{}
	}
	for _, table := range transferRoots {
		where := ""
		if table == "infrastructure_resources" {
			where = `WHERE NOT EXISTS(SELECT 1 FROM experiment_trials trial WHERE trial.operation_id=t.created_by_operation_id) AND NOT EXISTS(SELECT 1 FROM pipeline_run_stages stage JOIN experiment_trials trial ON trial.pipeline_run_id=stage.run_id WHERE stage.operation_id=t.created_by_operation_id OR stage.cleanup_operation_id=t.created_by_operation_id)`
		}
		state.Tables[table], err = transferRows(ctx, tx, table, where)
		if err != nil {
			return nil, err
		}
	}
	// Follow infrastructure provenance and typed artifact references, including
	// external inputs. Never copy unrelated operation history or experiment runs.
	seen := map[string]bool{}
	for {
		pending := map[string][]string{}
		for _, rows := range state.Tables {
			for _, row := range rows {
				raw, _ := json.Marshal(row)
				for _, match := range transferReference.FindAllSubmatch(raw, -1) {
					key := string(match[1])
					if seen[key] {
						continue
					}
					seen[key] = true
					table := map[string]string{"op": "operations", "art": "artifacts", "pipe": "pipelines", "run": "pipeline_runs"}[strings.SplitN(key, "_", 2)[0]]
					pending[table] = append(pending[table], key)
				}
			}
		}
		if len(pending) == 0 {
			break
		}
		for table, ids := range pending {
			if table == "operations" || table == "pipeline_runs" {
				field := "operation_id"
				if table == "pipeline_runs" {
					field = "pipeline_run_id"
				}
				var experiment bool
				query := `SELECT EXISTS(SELECT 1 FROM experiment_trials WHERE ` + field + `=ANY($1))`
				if table == "operations" {
					query += ` OR EXISTS(SELECT 1 FROM pipeline_run_stages s JOIN experiment_trials t ON t.pipeline_run_id=s.run_id WHERE s.operation_id=ANY($1) OR s.cleanup_operation_id=ANY($1))`
				}
				if err = tx.QueryRow(ctx, query, ids).Scan(&experiment); err != nil {
					return nil, err
				}
				if experiment {
					return nil, errors.New("infrastructure references experiment execution data; remove that reference before export")
				}
			}
			rows, e := transferRows(ctx, tx, table, "WHERE id=ANY($1)", ids)
			if e != nil {
				return nil, e
			}
			state.Tables[table] = append(state.Tables[table], rows...)
			if table == "operations" {
				steps, e := transferRows(ctx, tx, "operation_steps", "WHERE operation_id=ANY($1)", ids)
				if e != nil {
					return nil, e
				}
				state.Tables["operation_steps"] = append(state.Tables["operation_steps"], steps...)
				objects, e := transferRows(ctx, tx, "artifacts", "WHERE operation_id=ANY($1)", ids)
				if e != nil {
					return nil, e
				}
				for _, row := range objects {
					key := transfer.String(row, "id")
					if !seen[key] {
						state.Tables["artifacts"] = append(state.Tables["artifacts"], row)
						seen[key] = true
					}
				}
			}
			if table == "pipeline_runs" {
				stages, e := transferRows(ctx, tx, "pipeline_run_stages", "WHERE run_id=ANY($1)", ids)
				if e != nil {
					return nil, e
				}
				state.Tables["pipeline_run_stages"] = append(state.Tables["pipeline_run_stages"], stages...)
			}
		}
	}
	// Retain only resource attribution events, not unrelated audit history.
	ids := []string{}
	paths := []string{}
	for _, table := range transferRoots {
		for _, row := range state.Tables[table] {
			identifier := transfer.String(row, "id")
			if identifier == "" {
				continue
			}
			ids = append(ids, identifier)
			for _, base := range []string{"connections", "credentials", "machine-templates", "infrastructure-services", "kubernetes-clusters", "experiment-configurations", "catalog/applications", "catalog/models", "catalog/strategies", "workspaces"} {
				path := "/api/v1/" + base + "/" + identifier
				paths = append(paths, path, path+"/sharing")
			}
		}
	}
	state.Tables["audit_events"], err = transferRows(ctx, tx, "audit_events", `WHERE outcome='succeeded' AND details->>'method' IN ('POST','PUT','PATCH') AND (target_id=ANY($1) OR details->>'path'=ANY($2)) ORDER BY sequence`, ids, paths)
	if err != nil {
		return nil, err
	}
	for _, row := range state.Tables["audit_events"] {
		delete(row, "sequence")
		var details map[string]json.RawMessage
		_ = json.Unmarshal(row["details"], &details)
		safe := transfer.Row{}
		for _, key := range []string{"method", "path", "status"} {
			if v, ok := details[key]; ok {
				safe[key] = v
			}
		}
		row["details"], _ = json.Marshal(safe)
	}
	for _, table := range []string{"pipeline_runs", "experiment_configurations"} {
		for _, row := range state.Tables[table] {
			transfer.Set(row, "owner_user_id", nil)
			if table == "experiment_configurations" {
				transfer.Set(row, "shared_with_everyone", false)
			}
		}
	}
	for _, table := range []string{"cluster_autoscaler_policies", "pool_autoscalers"} {
		for _, row := range state.Tables[table] {
			if table == "cluster_autoscaler_policies" {
				transfer.Set(row, "created_by", nil)
			}
			transfer.Set(row, "updated_by", nil)
			if table == "pool_autoscalers" {
				transfer.Set(row, "enabled", false)
				transfer.Set(row, "lease_id", "")
				transfer.Set(row, "cordoned_node", "")
				transfer.Set(row, "cordoned_owner", "")
				transfer.Set(row, "lease_until", nil)
				transfer.Set(row, "status", "idle")
				transfer.Set(row, "message", "")
				transfer.Set(row, "last_scaled_at", nil)
				transfer.Set(row, "empty_since", nil)
			}
		}
	}
	return state, tx.Commit(ctx)
}
func transferFresh(ctx context.Context, tx pgx.Tx) error {
	if err := transferIdle(ctx, tx); err != nil {
		return err
	}
	var exists bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM managed_resources) OR EXISTS(SELECT 1 FROM provider_connections) OR EXISTS(SELECT 1 FROM credentials) OR EXISTS(SELECT 1 FROM experiment_configurations) OR EXISTS(SELECT 1 FROM experiments) OR EXISTS(SELECT 1 FROM operations) OR EXISTS(SELECT 1 FROM pipelines) OR EXISTS(SELECT 1 FROM infrastructure_resources) OR EXISTS(SELECT 1 FROM artifacts) OR EXISTS(SELECT 1 FROM plugin_runtime_profiles) OR EXISTS(SELECT 1 FROM plugin_packages) OR EXISTS(SELECT 1 FROM plugin_import_jobs) OR EXISTS(SELECT 1 FROM catalog_applications WHERE origin<>'built-in') OR EXISTS(SELECT 1 FROM catalog_models WHERE origin='custom') OR EXISTS(SELECT 1 FROM cluster_autoscaler_policies)`).Scan(&exists)
	if err != nil {
		return err
	}
	if exists {
		return ErrTransferTarget
	}
	return nil
}

// transferTarget checks that this instance may receive an import: always idle,
// and empty unless the administrator confirmed that its state is replaced.
func transferTarget(ctx context.Context, tx pgx.Tx, replace bool) error {
	if replace {
		return transferIdle(ctx, tx)
	}
	return transferFresh(ctx, tx)
}

// transferReplace clears the state an import restores, so an archive can
// replace a populated instance. Experiments and saved comparisons depend on the
// replaced configurations and go with them; users, sessions and the audit
// trail stay. Stored objects are queued by exact key: imported objects share
// their operation folders, so whole folders must not be deleted.
func transferReplace(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `INSERT INTO artifact_deletions(storage_key) SELECT storage_key FROM artifacts UNION SELECT storage_key FROM experiment_figures ON CONFLICT DO NOTHING`); err != nil {
		return err
	}
	quoted := []string{}
	for _, table := range append(append([]string{}, transferTables...), "experiments", "plugin_import_jobs", "result_comparisons") {
		if table != "audit_events" {
			quoted = append(quoted, pgx.Identifier{table}.Sanitize())
		}
	}
	_, err := tx.Exec(ctx, `TRUNCATE `+strings.Join(quoted, ",")+` CASCADE`)
	return err
}

func validateState(state *transfer.State) error {
	if state.Format != 1 || len(state.Tables) != len(transferTables) {
		return errors.New("invalid state archive tables")
	}
	for _, table := range transferTables {
		rows, ok := state.Tables[table]
		if !ok || len(rows) > 100000 {
			return errors.New("invalid state archive tables")
		}
		seen := map[string]bool{}
		for _, row := range rows {
			if row == nil {
				return errors.New("invalid state archive row")
			}
			if identifier := transfer.String(row, "id"); identifier != "" {
				if seen[identifier] {
					return errors.New("duplicate state archive row")
				}
				seen[identifier] = true
			}
			status := transfer.String(row, "status")
			if table == "operations" && (status == "queued" || status == "prechecking" || status == "running" || status == "verifying") || table == "pipeline_runs" && (status == "queued" || status == "running") {
				return errors.New("archive contains unfinished operations")
			}
		}
	}
	return nil
}

// CheckStateImport validates an archive and brings it up to this release when an older
// one exported it, so the import that follows receives current rows.
func (s *Store) CheckStateImport(ctx context.Context, state *transfer.State, replace bool) error {
	if err := validateState(state); err != nil {
		return err
	}
	if err := s.upgradeState(ctx, state); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	return transferTarget(ctx, tx, replace)
}

// transferCurrent rejects an archive whose schema differs from this database's, for
// instance because the instance was upgraded after the archive was checked.
func transferCurrent(ctx context.Context, tx pgx.Tx, state *transfer.State) error {
	applied, err := transferMigrations(ctx, tx)
	if err != nil {
		return err
	}
	if schemaHash(applied) != state.Schema {
		return ErrTransferSchema
	}
	return nil
}

// InstanceContents counts what an import would replace on this instance.
type InstanceContents struct {
	Connections    int `json:"connections"`
	Credentials    int `json:"credentials"`
	Resources      int `json:"resources"`
	Configurations int `json:"configurations"`
	Experiments    int `json:"experiments"`
}

// StateImportReadiness reports whether this instance could accept an import
// now, before an archive is chosen: nil, ErrTransferBusy or ErrTransferTarget,
// with the contents an import would replace when the instance holds data.
func (s *Store) StateImportReadiness(ctx context.Context) (InstanceContents, error) {
	var contents InstanceContents
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return contents, err
	}
	defer tx.Rollback(ctx)
	if err = transferFresh(ctx, tx); !errors.Is(err, ErrTransferTarget) {
		return contents, err
	}
	if scan := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM provider_connections),(SELECT count(*) FROM credentials),(SELECT count(*) FROM managed_resources),(SELECT count(*) FROM experiment_configurations),(SELECT count(*) FROM experiments)`).Scan(&contents.Connections, &contents.Credentials, &contents.Resources, &contents.Configurations, &contents.Experiments); scan != nil {
		return contents, scan
	}
	return contents, err
}

// ImportState commits metadata only after all objects are durable. Pending
// object cleanup is registered outside the transaction, so a process crash
// cannot leave untracked secret files behind. Success cancels cleanup atomically.
func (s *Store) ImportState(ctx context.Context, state *transfer.State, ownerID string, cleanupKeys []string, replace bool, writeObjects func() error) (err error) {
	if err = validateState(state); err != nil {
		return err
	}
	if err = s.upgradeState(ctx, state); err != nil {
		return err
	}
	// Register crash-safe cleanup before taking a transaction connection, so
	// imports also work with a pool limited to a single connection.
	if _, err = s.pool.Exec(ctx, `INSERT INTO artifact_deletions(storage_key,retry_after) SELECT key,now()+interval '1 hour' FROM unnest($1::text[]) key`, cleanupKeys); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			_, _ = s.pool.Exec(cleanup, `UPDATE artifact_deletions SET retry_after=now() WHERE storage_key=ANY($1)`, cleanupKeys)
		}
	}()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SET LOCAL lock_timeout='5s'`); err != nil {
		return err
	}
	locks := append(append([]string{}, transferTables...), "experiments", "configuration_suite_members", "plugin_import_jobs")
	sort.Strings(locks)
	quoted := []string{}
	for _, table := range locks {
		quoted = append(quoted, pgx.Identifier{table}.Sanitize())
	}
	if _, err = tx.Exec(ctx, `LOCK TABLE `+strings.Join(quoted, ",")+` IN EXCLUSIVE MODE`); err != nil {
		return fmt.Errorf("could not lock instance for import: %w", err)
	}
	if err = transferCurrent(ctx, tx, state); err != nil {
		return err
	}
	if err = transferTarget(ctx, tx, replace); err != nil {
		return err
	}
	if err = writeObjects(); err != nil {
		return err
	}
	if replace {
		if err = transferReplace(ctx, tx); err != nil {
			return err
		}
	}
	names := map[string]bool{}
	configs := state.Tables["experiment_configurations"]
	sort.SliceStable(configs, func(i, j int) bool {
		kind := func(row transfer.Row) string {
			var definition struct {
				Kind string `json:"kind"`
			}
			_ = json.Unmarshal(row["definition"], &definition)
			return definition.Kind
		}
		if (kind(configs[i]) == "suite") != (kind(configs[j]) == "suite") {
			return kind(configs[j]) == "suite"
		}
		return transfer.String(configs[i], "id") < transfer.String(configs[j], "id")
	})
	for _, row := range configs {
		transfer.Set(row, "owner_user_id", ownerID)
		transfer.Set(row, "shared_with_everyone", false)
		base := transfer.String(row, "name")
		name := base
		for n := 2; names[strings.ToLower(name)]; n++ {
			suffix := fmt.Sprintf(" (imported %d)", n)
			prefix := []rune(base)
			if len(prefix) > 120-len(suffix) {
				prefix = prefix[:120-len(suffix)]
			}
			name = string(prefix) + suffix
		}
		names[strings.ToLower(name)] = true
		transfer.Set(row, "name", name)
	}
	for _, table := range []string{"cluster_autoscaler_policies", "pool_autoscalers"} {
		for _, row := range state.Tables[table] {
			if table == "cluster_autoscaler_policies" {
				transfer.Set(row, "created_by", ownerID)
			}
			transfer.Set(row, "updated_by", ownerID)
		}
	}
	for _, row := range state.Tables["pipeline_runs"] {
		transfer.Set(row, "owner_user_id", ownerID)
	}
	for _, row := range state.Tables["managed_resources"] {
		if transfer.String(row, "kind") == "application-deployment" {
			var spec map[string]any
			if json.Unmarshal(row["spec"], &spec) == nil && spec != nil {
				spec["ownerUserId"] = ownerID
				row["spec"], _ = json.Marshal(spec)
			}
		}
	}
	if err = insertStateRows(ctx, tx, state); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `SELECT setval(pg_get_serial_sequence('plugin_packages','sequence'),greatest(coalesce((SELECT max(sequence) FROM plugin_packages),0)+1,1),false)`); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM artifact_deletions WHERE storage_key=ANY($1)`, cleanupKeys); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// insertStateRows writes an archive's rows in foreign key order, in place of the built-in
// catalog and workspace rows. The run/cluster cycle is cleared first and restored once the
// managed resources exist.
func insertStateRows(ctx context.Context, tx pgx.Tx, state *transfer.State) error {
	for _, table := range []string{"catalog_application_previews", "catalog_models", "catalog_applications", "workspaces"} {
		if _, err := tx.Exec(ctx, `DELETE FROM `+pgx.Identifier{table}.Sanitize()); err != nil {
			return err
		}
	}
	type patch struct {
		id    string
		value json.RawMessage
	}
	patches := []patch{}
	for _, row := range state.Tables["pipeline_runs"] {
		if value := row["cluster_resource_id"]; len(value) > 0 && string(value) != "null" {
			patches = append(patches, patch{transfer.String(row, "id"), value})
			transfer.Set(row, "cluster_resource_id", nil)
		}
	}
	for _, table := range transferTables {
		for _, row := range state.Tables[table] {
			if table == "provider_connections" || table == "managed_resources" {
				transfer.Set(row, "connectivity", nil)
				transfer.Set(row, "connectivity_failures", 0)
				transfer.Set(row, "connectivity_next_check_at", time.Now().UTC())
				transfer.Set(row, "connectivity_lease_id", nil)
			}
			raw, err := json.Marshal(row)
			if err != nil {
				return err
			}
			query := `INSERT INTO ` + pgx.Identifier{table}.Sanitize() + ` SELECT (jsonb_populate_record(NULL::` + pgx.Identifier{table}.Sanitize() + `,$1::jsonb)).*`
			if table == "audit_events" {
				query = `INSERT INTO audit_events(actor,action,target_type,target_id,outcome,details,created_at) SELECT actor,action,target_type,target_id,outcome,details,created_at FROM jsonb_populate_record(NULL::audit_events,$1::jsonb)`
			}
			if _, err = tx.Exec(ctx, query, raw); err != nil {
				return fmt.Errorf("invalid or conflicting %s data in archive: %w", table, err)
			}
		}
	}
	for _, p := range patches {
		if _, err := tx.Exec(ctx, `UPDATE pipeline_runs SET cluster_resource_id=$2 WHERE id=$1`, p.id, transfer.String(transfer.Row{"value": p.value}, "value")); err != nil {
			return err
		}
	}
	return nil
}
