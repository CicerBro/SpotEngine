package services

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"

	"app/downloads"
	"app/nntp"
	"app/retrieval"
	"app/spotnet"
	"app/spots"
	"app/support/settings"
	"app/support/usenet"
)

type Services struct {
	Defaults                   settings.Values[int]
	RegistrationOpen           bool
	PasswordResetsEnabled      bool
	ProvisionAdminCredentials  bool
	LoginMessage               string
	NewznabRateLimit           int
	ImageBrowserCacheTTL       time.Duration
	SpotwebDSN                 string
	BlacklistURL, WhitelistURL string
	Retrieval                  *retrieval.Service
	Downloads                  *downloads.Service
}

func PasswordResetsEnabled(env *config.Env) bool {
	return env.Bool("PASSWORD_RESETS_ENABLED", true)
}

func New(env *config.Env, app *laravel.App) Services {
	ctx := app.Context(context.Background())
	manager := usenet.New(db.From(ctx).Pool(), usenet.Config{
		Primary:        provider(env, "NNTP_"),
		Fallback:       provider(env, "NNTP_FALLBACK_"),
		Group:          env.String("NNTP_GROUP"),
		ReportGroup:    env.String("NNTP_REPORT_GROUP"),
		Connections:    env.Int("NNTP_CONNECTIONS", 20),
		WebConnections: env.Int("NNTP_WEB_CONNECTIONS", 4),
	})
	var media *downloads.Service
	scan := retrieval.Config{
		InitialArticles:   int64(env.Int("RETRIEVE_INITIAL_ARTICLES", 10000)),
		BatchSize:         env.Int("RETRIEVE_BATCH_SIZE", 0),
		OverviewBatchSize: env.Int("RETRIEVE_OVERVIEW_BATCH_SIZE", 0),
		EnrichLimit:       env.Int("ENRICH_LIMIT", 0),
		RetryLimit:        env.Int("ENRICH_RETRY_LIMIT", 0),
		RunRetentionDays:  env.Int("RUN_RETENTION_DAYS", 0),
		Parser:            spotnetParser(env),
		Evict:             func(id string) error { return media.Evict(id) },
	}.WithDefaults()
	catalog := retrieval.New(manager, scan)
	defaults := settings.Values[int]{
		BatchSize:         scan.BatchSize,
		OverviewBatchSize: scan.OverviewBatchSize,
		EnrichLimit:       scan.EnrichLimit,
		RetryLimit:        scan.RetryLimit,
		RunDays:           scan.RunRetentionDays,
		NZBDays:           env.Int("CACHE_NZB_RETENTION_DAYS", 30),
		ImageDays:         env.Int("CACHE_IMAGE_RETENTION_DAYS", 30),
		DownloadDays:      env.Int("DOWNLOAD_RETENTION_DAYS", 90),
	}
	const day = 24 * time.Hour
	media = downloads.New(downloads.Config{
		Root:             app.Config().App.StoragePath("app", "cache"),
		NZBRetention:     time.Duration(defaults.NZBDays) * day,
		ImageRetention:   time.Duration(defaults.ImageDays) * day,
		HistoryRetention: time.Duration(defaults.DownloadDays) * day,
	}, manager, func(ctx context.Context, id string) (spots.Spot, error) {
		spot, err := catalog.EnrichOnDemand(ctx, id)
		if errors.Is(err, retrieval.ErrEnrichmentUnavailable) {
			return spot, errors.Join(downloads.ErrUnavailable, err)
		}
		return spot, err
	})
	return Services{
		Defaults:                  defaults,
		RegistrationOpen:          env.Bool("REGISTRATION_OPEN"),
		PasswordResetsEnabled:     PasswordResetsEnabled(env),
		ProvisionAdminCredentials: env.Bool("PROVISIONING_ALLOW_ADMIN_CREDENTIALS"),
		LoginMessage:              strings.TrimSpace(env.String("LOGIN_MESSAGE")),
		NewznabRateLimit:          max(1, env.Int("NEWZNAB_RATE_LIMIT_PER_MINUTE", 60)),
		ImageBrowserCacheTTL:      time.Duration(env.Int("CACHE_IMAGE_BROWSER_DAYS", 30)) * day,
		SpotwebDSN:                env.String("SPOTWEB_DB_DSN"),
		BlacklistURL:              env.String("SPOTENGINE_BLACKLIST_URL", "https://spotlist.store/spotnet/blacklist.xml"),
		WhitelistURL:              env.String("SPOTENGINE_WHITELIST_URL", "https://spotlist.store/spotnet/whitelist.xml"),
		Retrieval:                 catalog,
		Downloads:                 media,
	}
}

func spotnetParser(env *config.Env) spotnet.Parser {
	const setting = "SPOTNET_VERIFY_LEGACY_POSTER_SIGNATURES"
	verify := env.Bool(setting, true)
	if _, ok := env.Lookup(setting); !ok {
		verify = env.Bool("SPOTNET_VERIFY_LEGACY_USERS", true)
	}
	return spotnet.Parser{
		ModeratorKeys:                env.Value("SPOTNET_MODERATOR_KEYS", spotnet.DefaultModeratorKeys(), spotnet.ParseModeratorKeys),
		VerifyLegacyPosterSignatures: verify,
	}
}

// CheckSignatureSupport refuses to start without OpenSSL when the settings rely
// on it. Removals and poster ownership would otherwise stop working silently.
func CheckSignatureSupport(env *config.Env, available bool) error {
	if available || !spotnetParser(env).NeedsLegacyVerification() {
		return nil
	}
	return errors.New("SpotEngine needs OpenSSL 3 or 4 (libcrypto) to verify Team ONG and older poster signatures: " +
		"install it, or set SPOTNET_MODERATOR_KEYS=none and SPOTNET_VERIFY_LEGACY_POSTER_SIGNATURES=false to run without them")
}

func parsePipelineDepth(value string) (int, error) {
	if value == "auto" {
		return 0, nil
	}
	depth, err := strconv.Atoi(value)
	if err != nil || depth < 1 || depth > 100 {
		return 0, errors.New("must be auto or an integer from 1 to 100")
	}
	return depth, nil
}

func provider(env *config.Env, prefix string) usenet.Provider {
	host := env.String(prefix + "HOST")
	if host == "" {
		return usenet.Provider{}
	}
	pipeline := env.Bool("NNTP_PIPELINE")
	depth := env.Value("NNTP_PIPELINE_DEPTH", 0, parsePipelineDepth)
	auto := pipeline && depth == 0 && prefix == "NNTP_"
	if auto {
		depth = 100
	} else if depth == 0 {
		depth = nntp.DefaultPipelineDepth
	}
	secure := env.Bool(prefix+"TLS", true)
	port := 563
	if !secure {
		port = 119
	}
	addr := net.JoinHostPort(host, strconv.Itoa(env.Int(prefix+"PORT", port)))
	timeout := time.Duration(env.Int("NNTP_TIMEOUT", 15)) * time.Second
	return usenet.Provider{
		Name:         env.String(prefix+"NAME", addr),
		AutoPipeline: auto,
		NNTP: nntp.Config{
			Address: addr, TLS: secure, Username: env.String(prefix + "USERNAME"), Password: env.String(prefix + "PASSWORD"),
			ConnectTimeout: timeout, ReadTimeout: timeout, WriteTimeout: timeout,
			Pipeline: pipeline, Compression: env.Bool("NNTP_COMPRESS"),
			// Allow 128 bytes per HEAD on average while retaining a separate byte limit.
			Limits: nntp.Limits{PipelineDepth: depth, PipelineBytes: max(nntp.DefaultPipelineBytes, 128*depth)},
		},
	}
}

func From(ctx context.Context) *Services {
	return laravel.ServicesOf[*Services](ctx)
}
