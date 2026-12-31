package admin

import (
	"context"
	"fmt"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/db"
)

type Dashboard struct {
	Users          int                `json:"users"`
	Providers      []ProviderProgress `json:"providers"`
	Enrichment     []EnrichmentCount  `json:"enrichment"`
	Reasons        []ReasonCount      `json:"reasons"`
	RecentRuns     []Run              `json:"recent_runs"`
	FailedJobs     int                `json:"failed_jobs"`
	DownloadErrors int64              `json:"download_errors"`
}

type ProviderProgress struct {
	Provider       string     `json:"provider"`
	Newsgroup      string     `json:"newsgroup"`
	Lag            *int64     `json:"lag"`
	LastSuccess    *time.Time `json:"last_success"`
	LastOutcome    *string    `json:"last_outcome"`
	LastFinishedAt *time.Time `json:"last_finished_at"`
}

type EnrichmentCount struct {
	State string `json:"state"`
	Count int64  `json:"count"`
}

type ReasonCount struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
	Count  int64  `json:"count"`
}

type Run struct {
	ID               int64                     `json:"id"`
	Command          string                    `json:"command"`
	Provider         string                    `json:"provider"`
	Newsgroup        string                    `json:"newsgroup"`
	StartedAt        time.Time                 `json:"started_at"`
	FinishedAt       *time.Time                `json:"finished_at"`
	Outcome          string                    `json:"outcome"`
	Added            int64                     `json:"added"`
	Enriched         int64                     `json:"enriched"`
	Rejected         int64                     `json:"rejected"`
	Deleted          int64                     `json:"deleted"`
	RejectionReasons db.JSON[map[string]int64] `json:"rejection_reasons"`
	DeletionReasons  db.JSON[map[string]int64] `json:"deletion_reasons"`
}

func operations(ctx context.Context) (Dashboard, error) {
	users, err := db.Table("users").Count(ctx)
	if err != nil {
		return Dashboard{}, fmt.Errorf("count users: %w", err)
	}
	providers, err := db.Select[ProviderProgress](ctx, providerProgressSQL)
	if err != nil {
		return Dashboard{}, fmt.Errorf("load provider checkpoints: %w", err)
	}
	states, err := db.Select[EnrichmentCount](ctx, enrichmentCountSQL)
	if err != nil {
		return Dashboard{}, fmt.Errorf("count enrichment states: %w", err)
	}
	reasons, err := db.Select[ReasonCount](ctx, `
		SELECT kind, reason, sum(value::bigint)::bigint AS count
		FROM (SELECT * FROM retrieval_runs WHERE rejected > 0 OR deleted > 0) AS runs
		CROSS JOIN LATERAL (VALUES ('rejected', rejection_reasons), ('deleted', deletion_reasons)) AS counts(kind, reasons)
		CROSS JOIN LATERAL jsonb_each_text(counts.reasons) AS breakdown(reason, value)
		GROUP BY kind, reason ORDER BY kind, reason`)
	if err != nil {
		return Dashboard{}, fmt.Errorf("count spot outcomes: %w", err)
	}
	runs, err := db.Select[Run](ctx, `
		SELECT id, command, provider, newsgroup, started_at, finished_at, outcome,
		       added, enriched, rejected, deleted, rejection_reasons, deletion_reasons
		FROM retrieval_runs WHERE command <> 'on-demand'
		ORDER BY started_at DESC, id DESC LIMIT 20`)
	if err != nil {
		return Dashboard{}, fmt.Errorf("load recent retrieval runs: %w", err)
	}
	failedJobs, err := failedJobCount(ctx)
	if err != nil {
		return Dashboard{}, fmt.Errorf("count failed jobs: %w", err)
	}
	today := date.Now(ctx).UTC()
	const day = "2006-01-02"
	downloadErrors, err := db.SelectOne[int64](ctx, `
		SELECT coalesce(sum(attempts), 0)::bigint FROM download_failures
		WHERE day BETWEEN ?::date AND ?::date`, today.AddDate(0, 0, -6).Format(day), today.Format(day))
	if err != nil {
		return Dashboard{}, fmt.Errorf("count download errors: %w", err)
	}
	return Dashboard{
		Users: users, Providers: providers, Enrichment: states, Reasons: reasons, RecentRuns: runs,
		FailedJobs: failedJobs, DownloadErrors: downloadErrors,
	}, nil
}

func failedJobCount(ctx context.Context) (int, error) {
	failed := config.From(ctx).Queue.Failed
	if failed.Discard {
		return 0, nil
	}
	if failed.Connection != "" {
		ctx = db.Connection(ctx, failed.Connection)
	}
	return db.Table(failed.Table).Count(ctx)
}

// Each unfinished state has a small partial index. The rest is enriched.
const enrichmentCountSQL = `
	WITH unfinished AS MATERIALIZED (
	    SELECT 'pending' AS state, count(*) AS count FROM spots WHERE enrichment_state = 'pending'
	    UNION ALL
	    SELECT 'retryable', count(*) FROM spots WHERE enrichment_state = 'retryable'
	    UNION ALL
	    SELECT 'failed', count(*) FROM spots WHERE enrichment_state = 'failed'
	), counts AS (
	    SELECT state, count FROM unfinished
	    UNION ALL
	    SELECT 'enriched', (SELECT count(*) FROM spots) - (SELECT sum(count) FROM unfinished)::bigint
	)
	SELECT state, count FROM counts WHERE count > 0`

const providerProgressSQL = `
	WITH providers AS (
	    SELECT provider, newsgroup FROM usenet_states
	    UNION
	    SELECT provider, newsgroup FROM retrieval_runs WHERE command IN ('retrieve', 'reports') AND provider <> '' AND newsgroup <> ''
	)
	SELECT providers.provider, providers.newsgroup,
	       CASE WHEN states.upstream_article > 0 THEN greatest(states.upstream_article - states.forward_article, 0) ELSE last_lag.lag END AS lag,
	       success.last_success, latest.outcome AS last_outcome, latest.finished_at AS last_finished_at
	FROM providers
	LEFT JOIN usenet_states AS states USING (provider, newsgroup)
	LEFT JOIN LATERAL (
	    SELECT finished_at AS last_success FROM retrieval_runs AS run
	    WHERE run.provider = providers.provider AND run.newsgroup = providers.newsgroup AND command IN ('retrieve', 'reports') AND outcome = 'success'
	    ORDER BY finished_at DESC, id DESC LIMIT 1
	) AS success ON true
	LEFT JOIN LATERAL (
	    SELECT outcome, finished_at FROM retrieval_runs AS run
	    WHERE run.provider = providers.provider AND run.newsgroup = providers.newsgroup AND command IN ('retrieve', 'reports') AND finished_at IS NOT NULL
	    ORDER BY finished_at DESC, id DESC LIMIT 1
	) AS latest ON true
	LEFT JOIN LATERAL (
	    SELECT lag FROM retrieval_runs AS run
	    WHERE run.provider = providers.provider AND run.newsgroup = providers.newsgroup AND command IN ('retrieve', 'reports') AND finished_at IS NOT NULL AND lag IS NOT NULL
	    ORDER BY finished_at DESC, id DESC LIMIT 1
	) AS last_lag ON true
	ORDER BY providers.provider, providers.newsgroup`
