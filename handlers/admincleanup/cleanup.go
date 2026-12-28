package admincleanup

import (
	"fmt"

	"go.laravel.com/date"
	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/services"
	"app/support/settings"
)

type cleanupForm struct {
	Scope     string `json:"scope"`
	Days      int    `json:"days"`
	Confirmed bool   `json:"confirmed"`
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
	svc := services.From(r)
	var notice string
	switch form.Scope {
	case "files":
		result, err := svc.Downloads.PruneCache(r)
		if err != nil {
			return web.Fail(err)
		}
		notice = fmt.Sprintf("Removed %d NZB cache files and %d image cache files.", result.NZB, result.Images)
	case "downloads":
		count, err := svc.Downloads.PruneHistory(r)
		if err != nil {
			return web.Fail(err)
		}
		notice = fmt.Sprintf("Removed %d expired download history records.", count)
	case "runs":
		count, err := svc.Retrieval.PruneRuns(r)
		if err != nil {
			return web.Fail(err)
		}
		notice = fmt.Sprintf("Removed %d expired run history records.", count)
	case "spots":
		if form.Days < 1 || form.Days > 36500 {
			return web.Invalid("days", "Enter a retention period between 1 and 36500 days.")
		}
		if !form.Confirmed {
			return web.Invalid("confirmed", "Confirm that you want to delete these spots from the catalog.")
		}
		cutoff := date.Now(r).UTC().AddDate(0, 0, -form.Days)
		count, err := actions.DeleteOldSpots(r, cutoff, svc.Downloads.Evict)
		if err != nil {
			return web.Fail(err)
		}
		notice = fmt.Sprintf("Removed %d spots older than %d days.", count, form.Days)
	default:
		return web.Invalid("scope", "Choose a retention cleanup operation.")
	}
	inertia.Flash(r, "admin_notice", notice)
	return web.RedirectRoute("admin.cleanup")
}
