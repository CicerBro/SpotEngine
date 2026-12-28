package actions

import (
	"context"
	"fmt"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/validation"

	"app/models"
	"app/support/settings"
)

func UpdateSettings(ctx context.Context, actor *models.User, defaults settings.Values[int], patch settings.Values[validation.Sometimes[*int]]) error {
	return db.Transaction(ctx, func(ctx context.Context) error {
		current, err := db.SelectOne[settings.Values[*int]](ctx, "SELECT * FROM app_settings WHERE id = 1 FOR UPDATE")
		if err != nil {
			return fmt.Errorf("lock app settings: %w", err)
		}

		now := date.Now(ctx)
		updates := db.Values{}
		var changes []db.Values
		change := func(name string, field validation.Sometimes[*int], old *int, fallback int) {
			value, sent := field.Get()
			if !sent || (old == nil && value == nil) || (old != nil && value != nil && *old == *value) {
				return
			}
			updates[name] = value
			changes = append(changes, db.Values{
				"actor_id": actor.ID, "username": actor.Username, "created_at": now,
				"setting": name, "old_value": settings.Or(old, fallback),
				"new_value": settings.Or(value, fallback), "reset": value == nil,
			})
		}
		change("batch_size", patch.BatchSize, current.BatchSize, defaults.BatchSize)
		change("overview_batch_size", patch.OverviewBatchSize, current.OverviewBatchSize, defaults.OverviewBatchSize)
		change("enrich_limit", patch.EnrichLimit, current.EnrichLimit, defaults.EnrichLimit)
		change("retry_limit", patch.RetryLimit, current.RetryLimit, defaults.RetryLimit)
		change("nzb_days", patch.NZBDays, current.NZBDays, defaults.NZBDays)
		change("image_days", patch.ImageDays, current.ImageDays, defaults.ImageDays)
		change("download_days", patch.DownloadDays, current.DownloadDays, defaults.DownloadDays)
		change("run_days", patch.RunDays, current.RunDays, defaults.RunDays)
		if len(changes) == 0 {
			return nil
		}

		updates["updated_by"] = actor.ID
		updates["updated_at"] = now
		if _, err := db.Table("app_settings").WhereEq("id", 1).Update(ctx, updates); err != nil {
			return fmt.Errorf("save app settings: %w", err)
		}
		if err := db.Table("app_setting_changes").Insert(ctx, changes...); err != nil {
			return fmt.Errorf("record settings changes: %w", err)
		}
		return nil
	})
}
