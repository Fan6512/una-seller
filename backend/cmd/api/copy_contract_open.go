package main

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
)

// These commands are offline only. The explicit apply argument is an operator
// attestation that deployment isolation, backup and approval were checked.
// The existing session probe is rerun using the actual configured database.
func runCopyContract(dsn, command, action string, cfg meli.CopyControlConfig, cfgErr error) error {
	reopen := command == "copy-contract-reopen"
	if command != "copy-contract-open" && !reopen {
		return errors.New("unknown copy contract command")
	}
	if isolatedBatchBuild || cfgErr != nil || !cfg.Configured || cfg.Mode != "on" || cfg.PolicyVersion <= 0 || (!reopen && cfg.PolicyVersion != 1) {
		return errors.New("copy contract requires standard build and valid exact formal ON policy")
	}
	if action != "check" && action != "apply-after-offline-approval" {
		return errors.New("usage: api copy-contract-open|copy-contract-reopen check|apply-after-offline-approval")
	}
	if err := runCopySessionPreflight(dsn, string(cfg.SessionMode)); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := collections.Open(ctx, dsn)
	if err != nil {
		return errors.New("copy contract: database unavailable")
	}
	defer db.DB.Close()
	apply := action == "apply-after-offline-approval"
	operation := "initial copy contract"
	run := meli.PublishInitialCopyContract
	if reopen {
		operation = "copy contract maintenance reopen"
		run = meli.ReopenDrainedCopyContract
	}
	if err := run(ctx, db.DB, cfg, apply); err != nil {
		return err
	}
	if apply {
		log.Printf("%s applied; runtime mode remains OFF until a healthy authorized Worker starts", operation)
	} else {
		log.Printf("%s check passed; no contract or policy changes", operation)
	}
	return nil
}
