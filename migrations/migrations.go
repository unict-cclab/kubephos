// Package migrations embeds the changesets Liquibase applies, so the server can replay
// them, for instance to bring a state archive from an older release up to date. The
// image copies this same folder for Liquibase, so both always run the same statements.
package migrations

import (
	"embed"
	"strings"
)

//go:embed changes/*.sql
var changes embed.FS

// SQL returns the statements of a changeset, by the id databasechangelog records for it.
func SQL(id string) (string, error) {
	raw, err := changes.ReadFile("changes/" + strings.TrimSuffix(id, ".sql") + ".sql")
	return string(raw), err
}
