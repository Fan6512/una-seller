package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: cbt-scan-probe STORE_UUID EXPECTED_NICKNAME EXPECTED_PARENT_SELLER_ID")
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

	store, err := collections.Open(ctx, dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "could not open the configured database")
		os.Exit(1)
	}
	defer store.DB.Close()

	service, err := meli.NewReadOnlyListingScanProbe(store.DB, key)
	if err != nil {
		fmt.Fprintln(os.Stderr, "could not initialize the read-only scan probe")
		os.Exit(1)
	}

	report, probeErr := service.ProbeListingScan(ctx, os.Args[1], os.Args[2], os.Args[3])
	if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
		fmt.Fprintln(os.Stderr, "could not write the sanitized scan report")
		os.Exit(1)
	}
	if probeErr != nil {
		fmt.Fprintln(os.Stderr, "scan did not pass; inspect the sanitized report and correct the precondition before retrying")
		os.Exit(1)
	}
}
