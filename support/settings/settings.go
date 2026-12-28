package settings

import (
	"context"
	"fmt"

	"go.laravel.com/db"
)

// A nil override inherits the deployment default, including after a restart.
type Values[T any] struct {
	BatchSize         T `json:"batch_size"`
	OverviewBatchSize T `json:"overview_batch_size"`
	EnrichLimit       T `json:"enrich_limit"`
	RetryLimit        T `json:"retry_limit"`
	NZBDays           T `json:"nzb_days" db:"nzb_days"`
	ImageDays         T `json:"image_days"`
	DownloadDays      T `json:"download_days"`
	RunDays           T `json:"run_days"`
}

func Load(ctx context.Context) (Values[*int], error) {
	values, err := db.SelectOne[Values[*int]](db.Writer(ctx), "SELECT * FROM app_settings WHERE id = 1")
	if err != nil {
		return values, fmt.Errorf("read app settings: %w", err)
	}
	return values, nil
}

func Or(override *int, fallback int) int {
	if override != nil {
		return *override
	}
	return fallback
}
