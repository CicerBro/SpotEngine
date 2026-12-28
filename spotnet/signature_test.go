package spotnet

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestHEADVerification(t *testing.T) {
	private, public := syntheticKey(t)
	xml := "<Spotnet><Posting><Title>Signed Spot</Title><Description>=?UTF-8?Q?literal?=</Description><NZB><Segment>nzb@news</Segment></NZB></Posting></Spotnet>"
	signature := signFixture(t, private, xml)
	escape := strings.NewReplacer("+", "-p", "/", "-s", "=", "-e").Replace
	for _, tt := range []struct {
		name        string
		body        string
		signature   string
		modulus     string
		verified    bool
		description string
	}{
		{"regular", xml, signature, public.Modulus, true, "=?UTF-8?Q?literal?="},
		{"Spotnet escaped", xml, escape(signature), escape(public.Modulus), true, "=?UTF-8?Q?literal?="},
		{"MIME wire field", "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(xml)) + "?=", signature, public.Modulus, true, "=?UTF-8?Q?literal?="},
		{"tampered payload", strings.Replace(xml, "Signed Spot", "Changed", 1), signature, public.Modulus, false, "=?UTF-8?Q?literal?="},
		{"bad base64", xml, "!!!", public.Modulus, false, "=?UTF-8?Q?literal?="},
		{"missing signature", xml, "", public.Modulus, false, "=?UTF-8?Q?literal?="},
	} {
		t.Run(tt.name, func(t *testing.T) {
			spot, err := testParser().ParseHEAD(headLines(
				"X-XML: "+tt.body,
				"X-XML-Signature: "+tt.signature,
				"X-User-Key: <RSAKeyValue><Modulus>"+tt.modulus+"</Modulus>",
				" <Exponent>"+public.Exponent+"</Exponent></RSAKeyValue>",
			))
			if err != nil {
				t.Fatal(err)
			}
			if spot.Description != tt.description || spot.Verified != tt.verified || (spot.OwnerFingerprint != "") != tt.verified || spot.PosterKeyID == "" {
				t.Fatalf("unexpected verification state: %+v", spot)
			}
		})
	}
}

func TestPHPGeneratedSignature(t *testing.T) {
	// Generated from synthetic XML with the PHP fixture's openssl_sign settings.
	const modulus = "zlXRvKEgmKeW-sL5UY80azEFJRoJMPMX9JwzNDzy4f8v9wXKl8ajKldp8caiWOTUdmTErT8ZQAFEHE56qKIImiJq77d4EU-pqLkqOazgm8ej2YGc9OvKHwNXCBqVQdeXEh-s-powYLTWAy3vRMHf2FqiC0xTFJcMxoe49StwoPIAeK8-e"
	const signature = "tg4RYumHoeAkse-sKcbabzRscX4XKSdIB9IwIgtxcbpdC5r62aEuOU-pZGG78Vv2y9skwcutb-pk8-p9wOEeiVhQE4kjtCmbYcgDhiJBI8tOSiKdO4UZzVZaKvxjjsy9kv8bFlV7luXPwtpyhYg1UDrO-pRsSwyVgfK2VtoUP0CU12xU-e"
	spot, err := testParser().ParseHEAD(headLines(
		"X-XML: <Spotnet><Posting><Title>PHP signed fixture</Title>",
		"\t<NZB><Segment>nzb@news</Segment></NZB></Posting></Spotnet>",
		"X-XML-Signature: "+signature,
		"X-User-Key: <RSAKeyValue><Modulus>"+modulus+"</Modulus><Exponent>AQAB</Exponent></RSAKeyValue>",
	))
	if err != nil || !spot.Verified || spot.Title != "PHP signed fixture" {
		t.Fatalf("PHP signature fixture returned %+v, %v", spot, err)
	}
}

func TestSpotterID(t *testing.T) {
	for _, modulus := range []string{
		"rKflaUf7aBQ6pFGm34N/sf1klvSsk9RmCLQClebgdFfo8lXr1l7NKuty77wo4qsn",
		"rKflaUf7aBQ6pFGm34N-ssf1klvSsk9RmCLQClebgdFfo8lXr1l7NKuty77wo4qsn",
	} {
		if got, err := SpotterID(modulus); err != nil || got != "ziCA" {
			t.Errorf("SpotterID(%q) = %q, %v, want ziCA", modulus, got, err)
		}
	}
	for _, malformed := range []string{"", "!!!", "AAAA*****", strings.Repeat("a", maxKeyWireBytes+1)} {
		if _, err := SpotterID(malformed); err == nil {
			t.Errorf("accepted malformed modulus")
		}
	}
}

func TestSelfSignedOverviewProofAndOwnership(t *testing.T) {
	private, public := syntheticKey(t)
	const domain = "17a0.100.0.1771495200.0.NL"
	const id = "Spot-48271@example.test"
	signature := signFixture(t, private, "Example"+domain+"Poster")
	from := "Poster <" + public.Modulus + ".extra@" + domain + "." + signature + ">"
	p := testParser()
	for _, wireID := range []string{id, "<" + id + ">"} {
		got, err := p.ParseOverview("Example | tag", from, "", wireID)
		if err != nil || got.Spot.OwnerFingerprint != fingerprint(&private.PublicKey) || got.Spot.Verified {
			t.Fatalf("signed overview = %+v, %v", got, err)
		}
	}
	got, err := p.ParseOverview("Edited", from, "", id)
	if err != nil || got.Spot.OwnerFingerprint != "" {
		t.Fatalf("edited header conferred ownership: %+v, %v", got, err)
	}
	got, err = p.ParseOverview("Example", from, "", strings.ToLower(id))
	if !errors.Is(err, ErrInvalidProof) || !errors.Is(err, ErrNotSpot) || got.Spot.OwnerFingerprint != "" {
		t.Fatalf("invalid proof accepted: %+v, %v", got, err)
	}
}

func TestSelfSignedOverviewPreservesLegacyTitleBytes(t *testing.T) {
	private, public := syntheticKey(t)
	const domain = "17a0.100.0.1771495200.0.NL"
	const title = "Caf\xe9"
	signature := signFixture(t, private, title+domain+"Poster")
	from := "Poster <" + public.Modulus + "@" + domain + "." + signature + ">"
	got, err := testParser().ParseOverview(title+" | tag", from, "", "Spot-48271@example.test")
	if err != nil || got.Spot.Title != "Café" || got.Spot.OwnerFingerprint != fingerprint(&private.PublicKey) {
		t.Fatalf("legacy title = %+v, %v", got, err)
	}
}

func TestModeratorKeysAndSignedCommands(t *testing.T) {
	private, public := syntheticKey(t)
	configured, err := json.Marshal([]PublicKey{public})
	if err != nil {
		t.Fatal(err)
	}
	keys, err := ParseModeratorKeys(string(configured))
	if err != nil {
		t.Fatal(err)
	}
	p := testParser()
	p.ModeratorKeys = keys
	const signedDomain = "12a0.0.0.1771495200.0.NL"
	for _, command := range []string{"delete", "dispose", "remove"} {
		subject := command + " <target-msgid@spot.net>"
		if command == "dispose" {
			subject = "DISPOSE target-msgid@spot.net - Original title - Part 2"
		}
		if command == "remove" {
			subject = "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(subject)) + "?="
		}
		signature := signFixture(t, private, subject+signedDomain+"Moderator")
		from := "Moderator <key@" + signedDomain + "." + signature + ">"
		got, err := p.ParseOverview(subject, from, "Fri, 20 Feb 2026 10:00:00 +0000", "authenticated-moderation@spot.net")
		moderation := got.Moderation
		if err != nil || moderation == nil {
			t.Fatalf("ParseOverview(%q) = %+v, %v", subject, got, err)
		}
		if !moderation.GlobalModerator || moderation.SignerFingerprint != fingerprint(public.moderatorKey()) || moderation.TargetMessageID != "target-msgid@spot.net" || moderation.Command != command || moderation.Poster != "Moderator" || moderation.PostedAt.Unix() != 1771495200 {
			t.Fatalf("unexpected moderation: %+v", moderation)
		}
	}

	subject := "delete target@spot.net"
	signature := signFixture(t, private, subject+signedDomain+"Moderator")
	originalFrom := "Moderator <key@" + signedDomain + "." + signature + ">"
	for _, tt := range []struct {
		name    string
		parser  Parser
		subject string
		from    string
	}{
		{"rewritten target", p, "delete innocent@spot.net", originalFrom},
		{"appended unsigned title", p, subject + " - Edited title", originalFrom},
		{"rewritten timestamp", p, subject, strings.Replace(originalFrom, "1771495200", "1771495300", 1)},
		{"untrusted key", testParser(), subject, originalFrom},
		{"forged signature", p, subject, "Moderator <key@" + signedDomain + ".invalid>"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.parser.ParseOverview(tt.subject, tt.from, "", "forged-moderation@spot.net")
			if err != nil || got.Moderation != nil {
				t.Fatalf("expected ordinary overview, got %+v and %v", got, err)
			}
		})
	}

	personalDomain := "12a0.999.0.1771495200.0.NL"
	personalSignature := signFixture(t, private, subject+personalDomain+"Poster")
	personalFrom := "Poster <" + public.Modulus + "@" + personalDomain + "." + personalSignature + ">"
	got, err := testParser().ParseOverview(subject, personalFrom, "", "personal@spot.net")
	if err != nil || got.Moderation != nil {
		t.Fatalf("personal command without proof of work = %+v, %v", got, err)
	}
}

func TestLegacyModeratorKeyMustMatchTeamONG(t *testing.T) {
	// This is the 384-bit public key in the PHP reference configuration.
	const legacyKey = `[{"modulus":"ys8WSlqonQMWT8ubG0tAA2Q07P36E+CJmb875wSR1XH7IFhEi0CCwlUzNqBFhC+P","exponent":"AQAB"}]`
	if keys, err := ParseModeratorKeys(""); err != nil || len(keys) != 0 {
		t.Fatalf("empty moderator keys = %v, %v", keys, err)
	}
	for _, invalid := range []string{
		"team-ong-other",
		strings.Replace(legacyKey, "ys8W", "ys8X", 1),
		strings.Replace(legacyKey, "AQAB", "Aw==", 1),
	} {
		if _, err := ParseModeratorKeys(invalid); err == nil {
			t.Fatal("configured a different legacy key for automatic moderation")
		}
	}
	keys, err := ParseModeratorKeys(legacyKey)
	named, namedErr := ParseModeratorKeys("team-ong")
	if legacyVerifier() == nil {
		if err == nil || namedErr == nil {
			t.Fatal("accepted a legacy key without a verifier")
		}
		return
	}
	if err != nil || len(keys) != 1 || keys[0].moderatorKey() == nil || keys[0].rsaKey(false) != nil {
		t.Fatalf("unexpected Team ONG trust configuration: %v", err)
	}
	if namedErr != nil || len(named) != 1 || named[0] != keys[0] {
		t.Fatalf("team-ong did not select the published key: %v", namedErr)
	}
	p := testParser()
	p.ModeratorKeys = named
	p.VerifyLegacyPosterSignatures = true
	fake := strings.Repeat("A", 64)
	from := "Team ONG <key@12a0.0.0.1771495200.0.NL." + fake + ">"
	got, err := p.ParseOverview("delete target@spot.net", from, "", "forged@spot.net")
	if err != nil || got.Moderation != nil {
		t.Fatalf("forged Team ONG command = %+v, %v", got, err)
	}
	spot, err := p.ParseHEAD(headLines(
		"X-XML: <Spotnet><Posting><Title>Forged</Title><NZB><Segment>nzb@news</Segment></NZB></Posting></Spotnet>",
		"X-XML-Signature: "+fake,
		"X-User-Key: <RSAKeyValue><Modulus>"+keys[0].Modulus+"</Modulus><Exponent>AQAB</Exponent></RSAKeyValue>",
	))
	if err != nil || spot.Verified || spot.OwnerFingerprint != "" {
		t.Fatalf("forged legacy user verification = %+v, %v", spot, err)
	}
}

func TestLegacyUserSignature(t *testing.T) {
	// Go crypto/rsa TestVerifyPKCS1v15 public test vector.
	const modulus = "spkPScR9+ozUAK5qTRuKO2oTZCsj8osAO/uXeQremkzIK4sqgXR93sCLYpblOgjDMWh+8lxL9JNrocDmBB6dFQ=="
	const signature = "pPP6bqk7zdDFe+AgwRk+y/1vIAo9lcQJdpsClXj6DjNq2aNHYA5A066CO4x+a62IzAfB1Uw6FSPLu21Y78Nirg=="
	key := PublicKey{Modulus: modulus, Exponent: "AQAB"}
	if key.rsaKey(false) != nil || key.moderatorKey() != nil {
		t.Fatal("legacy user key trusted by default or as a moderator")
	}
	if legacyVerifier() == nil {
		if key.rsaKey(true) != nil {
			t.Fatal("accepted a user key without a verifier")
		}
		t.Skip("OpenSSL unavailable")
	}
	public := key.rsaKey(true)
	if !verifySignature("Test.\n", signature, public) {
		t.Fatal("valid legacy user signature rejected")
	}
	if verifySignature("Edited.\n", signature, public) || verifySignature("Test.\n", "A"+signature[1:], public) || verifySignature("Test.\n", signature[4:], public) {
		t.Fatal("invalid legacy signature accepted")
	}
}

func syntheticKey(t *testing.T) (*rsa.PrivateKey, PublicKey) {
	t.Helper()
	private, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	return private, PublicKey{
		Modulus:  base64.StdEncoding.EncodeToString(private.N.Bytes()),
		Exponent: "AQAB",
	}
}

func signFixture(t *testing.T, private *rsa.PrivateKey, payload string) string {
	t.Helper()
	digest := sha1.Sum([]byte(payload))
	signature, err := rsa.SignPKCS1v15(rand.Reader, private, crypto.SHA1, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(signature)
}

func TestSpotwebKeyRoles(t *testing.T) {
	keys := DefaultModeratorKeys()
	if len(keys) != 1 || keys[0].Modulus != teamONGModulus {
		t.Fatal("expected only Team ONG as global moderator")
	}
	if disabled, err := ParseModeratorKeys("none"); err != nil || len(disabled) != 0 {
		t.Fatal("global moderation must be optional")
	}
	for _, id := range []byte{'3', '4'} {
		key := clientKey(id)
		if legacyVerifier() != nil {
			if key == nil || key.N.BitLen() != 384 {
				t.Fatalf("missing client key %c", id)
			}
			pub := PublicKey{Modulus: base64.StdEncoding.EncodeToString(key.N.Bytes()), Exponent: "AQAB"}
			if pub.moderatorKey() != nil {
				t.Fatalf("client key %c trusted for moderation", id)
			}
		}
		from := "Poster <key@1" + string(id) + "a0.0.0.1771495200.0.NL.invalid>"
		if _, err := testParser().ParseOverview("Forged", from, "", "bad@spot.net"); err != ErrNotSpot {
			t.Fatalf("invalid client header: %v", err)
		}
	}
}
