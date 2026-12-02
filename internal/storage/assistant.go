package storage

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// AssistantConnection is the LocalAI service Angelo answers through: one the administrator
// runs, with an optional encrypted API key, or the AI server KubePhos created (ServerID),
// whose key and certificate stay in that server's encrypted result artifact.
type AssistantConnection struct {
	ServerID      string
	BaseURL       string
	Model         string
	Enabled       bool
	KeyNonce      []byte
	KeyCiphertext []byte
}

func (s *Store) AssistantConnection(ctx context.Context) (AssistantConnection, error) {
	var c AssistantConnection
	err := s.pool.QueryRow(ctx, `SELECT coalesce(server_id,''),base_url,model,enabled,key_nonce,key_ciphertext FROM assistant_connection WHERE id=1`).Scan(&c.ServerID, &c.BaseURL, &c.Model, &c.Enabled, &c.KeyNonce, &c.KeyCiphertext)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return c, err
}

func (s *Store) SaveAssistantConnection(ctx context.Context, c AssistantConnection) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO assistant_connection(id,server_id,base_url,model,enabled,key_nonce,key_ciphertext) VALUES(1,nullif($1,''),$2,$3,$4,$5,$6)
 ON CONFLICT(id) DO UPDATE SET server_id=excluded.server_id,base_url=excluded.base_url,model=excluded.model,enabled=excluded.enabled,
 key_nonce=excluded.key_nonce,key_ciphertext=excluded.key_ciphertext,updated_at=now()`, c.ServerID, c.BaseURL, c.Model, c.Enabled, c.KeyNonce, c.KeyCiphertext)
	return err
}

func (s *Store) SetAssistantEnabled(ctx context.Context, enabled bool) error {
	command, err := s.pool.Exec(ctx, `UPDATE assistant_connection SET enabled=$1,updated_at=now() WHERE id=1`, enabled)
	if err == nil && command.RowsAffected() == 0 {
		err = ErrNotFound
	}
	return err
}

func (s *Store) DeleteAssistantConnection(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM assistant_connection`)
	return err
}
