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

func TestMissingOpenSSLStopsStartupUnlessOptedOut(t *testing.T) {
	optOut := map[string]string{"SPOTNET_MODERATOR_KEYS": "none", "SPOTNET_VERIFY_LEGACY_POSTER_SIGNATURES": "false"}
	for _, tc := range []struct {
		name      string
		vars      map[string]string
		available bool
		fails     bool
	}{
		{"available", nil, true, false},
		{"defaults", nil, false, true},
		{"moderation only", map[string]string{"SPOTNET_VERIFY_LEGACY_POSTER_SIGNATURES": "false"}, false, true},
		{"posters only", map[string]string{"SPOTNET_MODERATOR_KEYS": "none"}, false, true},
		{"opted out", optOut, false, false},
	} {
		if err := CheckSignatureSupport(config.NewEnv(tc.vars), tc.available); (err != nil) != tc.fails {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

func TestProviderPipelineDepth(t *testing.T) {
	env := config.NewEnv(map[string]string{"NNTP_HOST": "primary.test"})
	cfg := provider(env, "NNTP_").NNTP
	if cfg.Pipeline || cfg.Limits.PipelineDepth != 10 || cfg.Limits.PipelineBytes != 2048 {
		t.Fatal("expected pipelining off with the original depth and byte limits")
	}
	for _, value := range []string{"", "auto", "25"} {
		vars := map[string]string{"NNTP_HOST": "primary.test", "NNTP_FALLBACK_HOST": "fallback.test", "NNTP_PIPELINE": "true"}
		if value != "" {
			vars["NNTP_PIPELINE_DEPTH"] = value
		}
		env := config.NewEnv(vars)
		primary, fallback := provider(env, "NNTP_"), provider(env, "NNTP_FALLBACK_")
		if err := env.Err(); err != nil {
			t.Fatal(err)
		}
		if value == "25" {
			if primary.AutoPipeline || primary.NNTP.Limits.PipelineDepth != 25 || fallback.NNTP.Limits.PipelineDepth != 25 {
				t.Fatal("numeric override did not pin both providers")
			}
		} else if !primary.AutoPipeline || primary.NNTP.Limits.PipelineDepth != 100 || fallback.AutoPipeline || fallback.NNTP.Limits.PipelineDepth != 10 {
			t.Fatal("automatic tuning should apply to primary enrichment only")
		}
	}
	for _, value := range []string{"0", "-1", "101", "bad"} {
		env := config.NewEnv(map[string]string{"NNTP_HOST": "primary.test", "NNTP_PIPELINE_DEPTH": value})
		provider(env, "NNTP_")
		if env.Err() == nil {
			t.Errorf("accepted invalid pipeline depth %q", value)
		}
	}
}
