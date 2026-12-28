package admincleanup

import (
	"go.laravel.com/date"
	"go.laravel.com/inertia"
	"go.laravel.com/queue"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/jobs"
	"app/services"
	"app/support/settings"
)

type cleanupForm struct {
	Scope     jobs.CleanupScope `json:"scope"`
	Days      int               `json:"days"`
	Confirmed bool              `json:"confirmed"`
}

func (f *cleanupForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Scope, rule.Required))
}

func Show(r *web.Request) *web.Response {
	overrides, err := settings.Load(r)
	if err != nil {
		return web.Fail(err)
	}
	defaults := services.From(r).Defaults
	return inertia.Render("admin/cleanup", inertia.Props{
		"nzb_days":      settings.Or(overrides.NZBDays, defaults.NZBDays),
		"image_days":    settings.Or(overrides.ImageDays, defaults.ImageDays),
		"download_days": settings.Or(overrides.DownloadDays, defaults.DownloadDays),
		"run_days":      settings.Or(overrides.RunDays, defaults.RunDays),
	})
}

func Store(r *web.Request) *web.Response {
	form, err := r.Validate[cleanupForm]()
	if err != nil {
		return web.Fail(err)
	}
	job := jobs.Cleanup{Scope: form.Scope}
	switch form.Scope {
	case jobs.CleanupFiles, jobs.CleanupDownloads, jobs.CleanupRuns:
	case jobs.CleanupSpots:
		if form.Days < 1 || form.Days > 36500 {
			return web.Invalid("days", "Enter a retention period between 1 and 36500 days.")
		}
		if !form.Confirmed {
			return web.Invalid("confirmed", "Confirm that you want to delete these spots from the catalog.")
		}
		job.SpotsBefore = date.Now(r).UTC().AddDate(0, 0, -form.Days)
	default:
		return web.Invalid("scope", "Choose a retention cleanup operation.")
	}
	id, err := queue.Dispatch(r, job)
	if err != nil {
		return web.Fail(err)
	}
	notice := "Cleanup queued. It runs in the background."
	if id == "" {
		notice = "This cleanup is already queued or running. Try again when it finishes."
	}
	inertia.Flash(r, "admin_notice", notice)
	return web.RedirectRoute("admin.cleanup")
}
