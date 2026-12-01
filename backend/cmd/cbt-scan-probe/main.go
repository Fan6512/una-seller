package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/meli"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: cbt-scan-probe UNIQUE_STORE_NICKNAME")
		os.Exit(2)
	}
	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	key := strings.TrimSpace(os.Getenv("MELI_TOKEN_ENCRYPTION_KEY"))
	if dsn == "" || key == "" {
		fmt.Fprintln(os.Stderr, "DATABASE_URL and MELI_TOKEN_ENCRYPTION_KEY are required in the private server environment")
		os.Exit(2)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	db, err := openReadOnlyDatabase(ctx, dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "could not open the configured database in read-only mode")
		os.Exit(1)
	}
	defer db.Close()

	service, err := meli.NewReadOnlyListingScanProbe(db, key)
	if err != nil {
		fmt.Fprintln(os.Stderr, "could not initialize the read-only scan probe")
		os.Exit(1)
	}

	report, probeErr := service.ProbeListingScan(ctx, os.Args[1])
	if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
		fmt.Fprintln(os.Stderr, "could not write the sanitized scan report")
		os.Exit(1)
	}
	if probeErr != nil {
		fmt.Fprintln(os.Stderr, "scan did not pass; inspect the sanitized report and correct the precondition before retrying")
		os.Exit(1)
	}
}

func openReadOnlyDatabase(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 2
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = make(map[string]string)
	}
	cfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	// The pooler in front of the production database drops startup parameters,
	// so the read-only default is also set and verified on every pooled
	// connection. The probe fails closed rather than run on a writable session.
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		if _, err := conn.Exec(ctx, "set default_transaction_read_only = on"); err != nil {
			return err
		}
		var readOnly string
		if err := conn.QueryRow(ctx, "select current_setting('default_transaction_read_only')").Scan(&readOnly); err != nil {
			return err
		}
		if readOnly != "on" {
			return errors.New("read-only session could not be established")
		}
		return nil
	}

	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
