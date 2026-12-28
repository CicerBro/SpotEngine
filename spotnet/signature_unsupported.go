//go:build (!linux && !darwin) || android || ios

package spotnet

func loadLegacyVerifier() legacyVerifyFunc { return nil }
