package db

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/finalfactory/finalcloud/modules/mail/internal/crypto"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations.sql
var migrationsSQL string

func Connect(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("create pgx pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	if _, err := pool.Exec(ctx, migrationsSQL); err != nil {
		pool.Close()
		return nil, fmt.Errorf("apply mail migrations: %w", err)
	}
	return pool, nil
}

// MigrateCredentials rewraps pre-subkey passwords under the dedicated key.
// An unreadable row must never be overwritten.
func MigrateCredentials(ctx context.Context, pool *pgxpool.Pool, legacy, current *crypto.Box) error {
	return MigrateCredentialsMulti(ctx, pool, current, legacy)
}

// MigrateCredentialsMulti rewraps passwords encrypted under any legacy box into
// current. Unreadable rows are never overwritten; if any remain unreadable, their
// IDs are reported in the returned error after migrating all readable rows.
func MigrateCredentialsMulti(ctx context.Context, pool *pgxpool.Pool, current *crypto.Box, legacy ...*crypto.Box) error {
	var failed []string
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT id,password_enc FROM mail_accounts FOR UPDATE")
		if err != nil {
			return err
		}
		type credential struct{ ID, Encrypted string }
		accounts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[credential])
		if err != nil {
			return err
		}
		for _, a := range accounts {
			if _, err := current.Decrypt(a.Encrypted); err == nil {
				continue
			}
			var plain string
			var decrypted bool
			for _, box := range legacy {
				if box == nil {
					continue
				}
				if p, err := box.Decrypt(a.Encrypted); err == nil {
					plain = p
					decrypted = true
					break
				}
			}
			if !decrypted {
				failed = append(failed, a.ID)
				_, _ = tx.Exec(ctx, "UPDATE mail_accounts SET last_error=$1 WHERE id=$2", "Credentials need to be re-saved in Mail settings", a.ID)
				continue
			}
			enc, err := current.Encrypt(plain)
			if err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, "UPDATE mail_accounts SET password_enc=$1, last_error='' WHERE id=$2", enc, a.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(failed) > 0 {
		return fmt.Errorf("cannot decrypt %d account(s) (%v); re-save password in Mail settings", len(failed), failed)
	}
	return nil
}
