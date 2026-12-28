package services

import (
	"testing"

	"go.laravel.com/config"
)

func TestSpotnetVerificationDefaultsAndOverrides(t *testing.T) {
	for _, tc := range []struct {
		name       string
		vars       map[string]string
		legacy     bool
		moderators int
	}{
		{"defaults", nil, true, 1},
		{"legacy setting", map[string]string{"SPOTNET_VERIFY_LEGACY_USERS": "false"}, false, 1},
		{"poster opt out", map[string]string{"SPOTNET_VERIFY_LEGACY_POSTER_SIGNATURES": "false"}, false, 1},
		{"global opt out", map[string]string{"SPOTNET_MODERATOR_KEYS": "none"}, true, 0},
		{"explicit replacement", map[string]string{"SPOTNET_VERIFY_LEGACY_POSTER_SIGNATURES": "true", "SPOTNET_VERIFY_LEGACY_USERS": "false", "SPOTNET_MODERATOR_KEYS": "[]"}, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := config.NewEnv(tc.vars)
			parser := spotnetParser(env)
			if err := env.Err(); err != nil {
				t.Fatal(err)
			}
			if parser.VerifyLegacyPosterSignatures != tc.legacy || len(parser.ModeratorKeys) != tc.moderators {
				t.Fatalf("legacy poster verification = %t, moderator keys = %d", parser.VerifyLegacyPosterSignatures, len(parser.ModeratorKeys))
			}
		})
	}
}
