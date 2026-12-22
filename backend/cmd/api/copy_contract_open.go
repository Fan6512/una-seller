package main

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
)

// This command is offline only. The explicit apply argument is an operator
// attestation that deployment isolation, backup and approval were checked.
// The existing session probe is rerun using the actual configured database.
func runInitialCopyContract(dsn, action string, cfg meli.CopyControlConfig, cfgErr error) error {
	if isolatedBatchBuild || cfgErr != nil || !cfg.Configured || cfg.Mode != "on" || cfg.PolicyVersion != 1 {
		return errors.New("initial copy contract requires standard build and valid formal ON policy version one")
	}
	if action != "check" && action != "apply-after-offline-approval" {
		return errors.New("usage: api copy-contract-open check|apply-after-offline-approval")
	}
	if err := runCopySessionPreflight(dsn, string(cfg.SessionMode)); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := collections.Open(ctx, dsn)
	if err != nil {
		return errors.New("initial copy contract: database unavailable")
	}
	defer db.DB.Close()
	apply := action == "apply-after-offline-approval"
	if err := meli.PublishInitialCopyContract(ctx, db.DB, cfg, apply); err != nil {
		return err
	}
	if apply {
		log.Print("initial copy contract published; runtime mode remains OFF until a healthy authorized Worker starts")
	} else {
		log.Print("initial copy contract check passed; no contract or policy changes")
	}
	return nil
}
