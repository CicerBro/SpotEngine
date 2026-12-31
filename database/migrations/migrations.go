package migrations

import "go.laravel.com/db"

var All = []db.Migration{
	{Name: "0001_01_01_000000_create_users_table", Run: createUsersTable},
	{Name: "0001_01_01_000001_create_sessions_table", Run: createSessionsTable},
	{Name: "0001_01_01_000002_create_cache_table", Run: createCacheTable},
	{Name: "0001_01_01_000003_create_jobs_table", Run: createJobsTable},
	{Name: "0001_01_01_000004_create_account_security_events_table", Run: CreateAccountSecurityEventsTable},
	{Name: "2026_12_28_010020_create_catalog", Run: createCatalog},
	{Name: "2026_12_28_010021_create_retrieval", Run: createRetrieval},
	{Name: "2026_12_28_010022_create_download_failures_table", Run: CreateDownloadFailuresTable},
	{Name: "2026_12_28_010023_create_app_settings", Run: createAppSettings},
	{Name: "2026_12_28_010024_add_time_zone_to_users", Run: addTimeZoneToUsers},
	{Name: "2026_12_28_144113_add_backfilled_to_spot_moderations", Run: addBackfilledToSpotModerations},
	{Name: "2026_12_28_150700_reextract_imdb_identifiers", Run: reextractIMDbIdentifiers},
	{Name: "2026_12_28_174500_add_poster_and_tag_indexes_to_spots", Run: addPosterAndTagIndexesToSpots},
	{Name: "2026_12_28_190000_replace_text_search_indexes", Run: replaceTextSearchIndexes},
	{Name: "2026_12_28_190100_create_media_tables", Run: createMediaTables},
	{Name: "2026_12_29_010000_create_spot_reads", Run: createSpotReads},
	{Name: "2026_12_30_130351_make_media_identifiers_unique", Run: makeMediaIdentifiersUnique},
	{Name: "2026_12_31_114600_add_tv_and_movie_count_indexes_to_spots", Run: addTVAndMovieCountIndexesToSpots},
	{Name: "2026_12_31_124200_add_external_id_to_users", Run: addExternalIDToUsers},
	{Name: "2026_12_31_131400_tune_spots_autovacuum", Run: tuneSpotsAutovacuum},
	{Name: "2026_12_31_154500_create_spot_report_refs", Run: createSpotReportRefs},
	{Name: "2026_12_31_160700_move_report_counts_to_spots", Run: moveReportCountsToSpots},
}
