package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
	"github.com/jackc/pgx/v5"
)

type copyProbeIdentity struct {
	Role         string    `json:"role"`
	Login        string    `json:"login_role"`
	Database     string    `json:"database"`
	PGVersion    string    `json:"pg_version"`
	Superuser    bool      `json:"superuser"`
	BypassRLS    bool      `json:"bypassrls"`
	SchemaOwner  string    `json:"app_schema_owner"`
	PID          int32     `json:"-"`
	BackendStart time.Time `json:"-"`
}

func readCopyProbeIdentity(ctx context.Context, conn *pgx.Conn) (copyProbeIdentity, error) {
	var id copyProbeIdentity
	err := conn.QueryRow(ctx, `SELECT current_user,session_user,current_database(),current_setting('server_version'),
 r.rolsuper,r.rolbypassrls,COALESCE((SELECT pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname='app'),''),
 pg_backend_pid(),a.backend_start FROM pg_roles r,pg_stat_activity a
 WHERE r.rolname=current_user AND a.pid=pg_backend_pid()`).Scan(
		&id.Role, &id.Login, &id.Database, &id.PGVersion, &id.Superuser, &id.BypassRLS, &id.SchemaOwner, &id.PID, &id.BackendStart)
	return id, err
}

func copyProbeHeld(ctx context.Context, conn *pgx.Conn, key int64, id copyProbeIdentity) bool {
	var held bool
	err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks l JOIN pg_stat_activity a ON a.pid=l.pid
 WHERE a.pid=pg_backend_pid() AND a.pid=$1 AND a.backend_start=$2 AND l.locktype='advisory'
 AND l.granted AND l.mode='ExclusiveLock' AND l.database=a.datid
 AND l.classid=(($3::bigint>>32)&4294967295)::oid AND l.objid=($3::bigint&4294967295)::oid AND l.objsubid=1)`,
		id.PID, id.BackendStart, key).Scan(&held)
	return err == nil && held
}

// Inspect only a known Supabase endpoint shape. Do not infer that other
// hosts, ports, or proxies are direct; the hint is not affinity evidence.
func copyProbeEndpointHint(host string, port uint16) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	switch {
	case strings.HasPrefix(host, "db.") && strings.HasSuffix(host, ".supabase.co") && port == 5432:
		return "direct"
	case strings.HasSuffix(host, ".pooler.supabase.com") && port == 5432:
		return "verified_session"
	case strings.HasSuffix(host, ".pooler.supabase.com") && port == 6543:
		return "transaction"
	default:
		return "unknown"
	}
}

// Inspect uses the same database resolver/pool as the API but never
// acquires an advisory lock or discloses the configured endpoint or DSN.
func inspectCopySessionPreflight(dsn string) error {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return errors.New("inspect failed: API database configuration")
	}
	hint := copyProbeEndpointHint(cfg.Host, cfg.Port)
	for _, fallback := range cfg.Fallbacks {
		if copyProbeEndpointHint(fallback.Host, fallback.Port) != hint {
			hint = "unknown"
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := collections.Open(ctx, dsn)
	if err != nil {
		return errors.New("inspect failed: API database connection")
	}
	defer db.DB.Close()
	conn, err := db.DB.Acquire(ctx)
	if err != nil {
		return errors.New("inspect failed: API connection acquire")
	}
	defer conn.Release()
	id, err := readCopyProbeIdentity(ctx, conn.Conn())
	if err != nil {
		return errors.New("inspect failed: database role and identity")
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		Identity     copyProbeIdentity `json:"identity"`
		EndpointHint string            `json:"endpoint_mode_hint"`
		Affinity     string            `json:"affinity"`
	}{id, hint, "not_tested"})
}

// Explicit operator-only probe, using the same configuration resolver and
// pool constructor as the API. No migration, DDL, DML, Worker lock or HTTP.
// Only a random, non-Worker advisory lock is taken; all connections are closed.
// A successful sample is necessary, not proof of an unlimited future affinity.
func runCopySessionPreflight(dsn, mode string) error {
	if mode == "inspect" {
		return inspectCopySessionPreflight(dsn)
	}
	if mode != string(copycontrol.SessionDirect) && mode != string(copycontrol.SessionVerified) {
		return errors.New("probe denied: direct or verified_session declaration required")
	}
	// An explicit declaration cannot override a known incompatible endpoint.
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return errors.New("probe failed: API database configuration")
	}
	hint := copyProbeEndpointHint(cfg.Host, cfg.Port)
	if hint != "unknown" && hint != mode {
		return errors.New("probe denied: endpoint mode conflicts with declaration")
	}
	for _, fallback := range cfg.Fallbacks {
		hint := copyProbeEndpointHint(fallback.Host, fallback.Port)
		if hint != "unknown" && hint != mode {
			return errors.New("probe denied: fallback endpoint conflicts with declaration")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	db, err := collections.Open(ctx, dsn)
	if err != nil {
		return errors.New("probe failed: API database connection")
	}
	defer db.DB.Close()
	first, err := db.DB.Acquire(ctx)
	if err != nil {
		return errors.New("probe failed: dedicated connection")
	}
	holder := first.Hijack()
	defer closeCopyProbeConnection(holder)
	id, err := readCopyProbeIdentity(ctx, holder)
	if err != nil {
		return errors.New("probe failed: database role and identity")
	}
	var bytes [8]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return errors.New("probe failed: random key")
	}
	key := int64(binary.BigEndian.Uint64(bytes[:]))
	if key == copycontrol.WorkerLockKey {
		return errors.New("probe failed: reserved key collision")
	}
	var acquired bool
	if err := holder.QueryRow(ctx, "SELECT pg_try_advisory_lock($1::bigint)", key).Scan(&acquired); err != nil || !acquired {
		return errors.New("probe failed: isolated lock acquire")
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		_, _ = holder.Exec(cleanup, "SELECT pg_advisory_unlock($1::bigint)", key)
	}()
	second, err := db.DB.Acquire(ctx)
	if err != nil {
		return errors.New("probe failed: competitor connection")
	}
	competitor := second.Hijack()
	defer closeCopyProbeConnection(competitor)
	other, err := readCopyProbeIdentity(ctx, competitor)
	if err != nil || other.Role != id.Role || other.Login != id.Login || other.Database != id.Database ||
		other.PGVersion != id.PGVersion || other.PID == id.PID {
		return errors.New("probe failed: distinct equal-role competitor")
	}
	for i := 0; i < 5; i++ {
		tx, err := holder.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
		if err != nil {
			return errors.New("probe failed: read-only transaction")
		}
		var pid int32
		err = tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid)
		if err != nil || pid != id.PID {
			_ = tx.Rollback(ctx)
			return errors.New("probe failed: transaction backend changed")
		}
		if err := tx.Commit(ctx); err != nil {
			return errors.New("probe failed: read-only commit")
		}
		if err := competitor.QueryRow(ctx, "SELECT pg_try_advisory_lock($1::bigint)", key).Scan(&acquired); err != nil || acquired {
			if acquired {
				_, _ = competitor.Exec(ctx, "SELECT pg_advisory_unlock($1::bigint)", key)
			}
			return errors.New("probe failed: competitor acquired live lock")
		}
		if !copyProbeHeld(ctx, holder, key, id) {
			return errors.New("probe failed: affinity or lock ownership changed")
		}
		time.Sleep(200 * time.Millisecond)
	}
	// Closing the physical client must release the probe key, not the
	// production Worker key. Never start another Worker from this command.
	if err := holder.Close(ctx); err != nil {
		return errors.New("probe failed: holder close")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if err := competitor.QueryRow(ctx, "SELECT pg_try_advisory_lock($1::bigint)", key).Scan(&acquired); err != nil {
			return errors.New("probe failed: disconnect observation")
		}
		if acquired {
			break
		}
		if time.Now().After(deadline) {
			return errors.New("probe failed: lock retained after disconnect")
		}
		time.Sleep(100 * time.Millisecond)
	}
	var unlocked bool
	if err := competitor.QueryRow(ctx, "SELECT pg_advisory_unlock($1::bigint)", key).Scan(&unlocked); err != nil || !unlocked {
		return errors.New("probe failed: competitor unlock")
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		Identity copyProbeIdentity `json:"identity"`
		Mode     string            `json:"declared_mode"`
		Rounds   int               `json:"transaction_idle_competition_rounds"`
		Released bool              `json:"disconnect_released"`
	}{id, mode, 5, true})
}

func closeCopyProbeConnection(conn *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = conn.Close(ctx)
}
