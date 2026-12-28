package spotnet

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	minRSABits       = 1024
	maxRSABits       = 8192
	maxKeyWireBytes  = 4096
	maxModeratorKeys = 32
	// Spotnet key ID 2, published at https://github.com/spotnet/spotnet/wiki/Public-Keys
	teamONGModulus = "ys8WSlqonQMWT8ubG0tAA2Q07P36E+CJmb875wSR1XH7IFhEi0CCwlUzNqBFhC+P"
)

// PublicKey contains the unsigned big-endian RSA parameters in base64.
type PublicKey struct {
	Modulus  string `json:"modulus"`
	Exponent string `json:"exponent"`
}

func DefaultModeratorKeys() []PublicKey {
	return []PublicKey{{Modulus: teamONGModulus, Exponent: "AQAB"}}
}

// Spotweb's other two built-in keys sign spot headers and have no moderation authority.
func clientKey(id byte) *rsa.PublicKey {
	var modulus string
	switch id {
	case '3':
		modulus = "uiyChPV23eguLAJNttC/o0nAsxXgdjtvUvidV2JL+hjNzc4Tc/PPo2JdYvsqUsat"
	case '4':
		modulus = "1k6RNDVD6yBYWR6kHmwzmSud7JkNV4SMigBrs+jFgOK5Ldzwl17mKXJhl+su/GR9"
	default:
		return nil
	}
	return PublicKey{Modulus: modulus, Exponent: "AQAB"}.rsaKey(true)
}

// ParseModeratorKeys accepts the pinned Team ONG key by name or a JSON array of public keys.
func ParseModeratorKeys(value string) ([]PublicKey, error) {
	value = strings.TrimSpace(value)
	switch value {
	case "", "none":
		return nil, nil
	case "team-ong":
		keys := DefaultModeratorKeys()
		if keys[0].moderatorKey() == nil {
			return nil, errors.New("Team ONG verification requires a supported OpenSSL installation")
		}
		return keys, nil
	}
	if !strings.HasPrefix(value, "[") || len(value) > maxModeratorKeys*(2*maxKeyWireBytes+64) {
		return nil, errors.New("expected none, team-ong or a bounded JSON array of Spotnet moderator public keys")
	}
	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.DisallowUnknownFields()
	var keys []PublicKey
	if err := decoder.Decode(&keys); err != nil {
		return nil, errors.New("invalid Spotnet moderator public key JSON")
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF || len(keys) > maxModeratorKeys {
		return nil, errors.New("invalid Spotnet moderator public key array")
	}
	for i, key := range keys {
		if key.moderatorKey() == nil {
			return nil, fmt.Errorf("unsupported Spotnet moderator public key at position %d", i+1)
		}
	}
	return keys, nil
}

// SpotterID returns the short historical identifier for a base64 modulus.
// Ownership decisions require a verified public key fingerprint instead.
func SpotterID(modulus string) (string, error) {
	raw := decodePreparedBase64(modulus)
	if len(raw) == 0 || len(raw) > maxRSABits/8+1 {
		return "", errors.New("invalid Spotnet public modulus")
	}
	var hash [4]byte
	binary.LittleEndian.PutUint32(hash[:], crc32.ChecksumIEEE(raw))
	id := strings.NewReplacer("/", "", "+", "", "=", "").Replace(base64.StdEncoding.EncodeToString(hash[:]))
	if len(id) < 3 || len(id) > 6 {
		return "", errors.New("invalid Spotnet spotter ID")
	}
	return id, nil
}

var spotnetBase64 = strings.NewReplacer("-p", "+", "-s", "/", "-e", "=")

func decodePreparedBase64(value string) []byte {
	if len(value) == 0 || len(value) > maxKeyWireBytes {
		return nil
	}
	value = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n':
			return -1
		}
		return r
	}, spotnetBase64.Replace(value))
	encoder := base64.StdEncoding
	if !strings.Contains(value, "=") {
		encoder = base64.RawStdEncoding
	}
	raw, err := encoder.DecodeString(value)
	if err != nil {
		return nil
	}
	return raw
}

func (key PublicKey) moderatorKey() *rsa.PublicKey {
	public := key.rsaKey(true)
	if public != nil && public.N.BitLen() < minRSABits && base64.StdEncoding.EncodeToString(public.N.Bytes()) != teamONGModulus {
		return nil
	}
	return public
}

func (key PublicKey) rsaKey(allowLegacy bool) *rsa.PublicKey {
	modulus := decodePreparedBase64(key.Modulus)
	exponent := decodePreparedBase64(key.Exponent)
	if len(modulus) == 0 || len(modulus) > maxRSABits/8+1 || len(exponent) == 0 || len(exponent) > 4 {
		return nil
	}
	n := new(big.Int).SetBytes(modulus)
	e := new(big.Int).SetBytes(exponent).Uint64()
	if n.BitLen() > maxRSABits || n.Bit(0) == 0 || e < 3 || e > 1<<31-1 || e%2 == 0 {
		return nil
	}
	if n.BitLen() < minRSABits && (!allowLegacy || (n.BitLen() != 384 && n.BitLen() != 512) || e != 65537 || legacyVerifier() == nil) {
		return nil
	}
	return &rsa.PublicKey{N: n, E: int(e)}
}

// LegacyVerificationAvailable reports whether OpenSSL can check 384-bit and
// 512-bit keys, which Go refuses.
func LegacyVerificationAvailable() bool {
	return legacyVerifier() != nil
}

// NeedsLegacyVerification reports whether the parser trusts keys that Go refuses.
func (p Parser) NeedsLegacyVerification() bool {
	return p.VerifyLegacyPosterSignatures || slices.ContainsFunc(p.ModeratorKeys, func(key PublicKey) bool {
		return key.Modulus == teamONGModulus
	})
}

type legacyVerifyFunc func(*rsa.PublicKey, []byte, []byte) bool

var legacyVerifier = sync.OnceValue(loadLegacyVerifier)

func verifySignature(payload, signature string, key *rsa.PublicKey) bool {
	if payload == "" || key == nil {
		return false
	}
	rawSignature := decodePreparedBase64(signature)
	if len(rawSignature) != key.Size() {
		return false
	}
	if key.N.BitLen() < minRSABits {
		verify := legacyVerifier()
		return verify != nil && verify(key, rawSignature, []byte(payload))
	}
	digest := sha1.Sum([]byte(payload))
	return rsa.VerifyPKCS1v15(key, crypto.SHA1, digest[:], rawSignature) == nil
}

func fingerprint(key *rsa.PublicKey) string {
	digest := sha256.Sum256(x509.MarshalPKCS1PublicKey(key))
	return hex.EncodeToString(digest[:])
}

func publicKeyFromXML(value string) PublicKey {
	if value == "" || len(value) > 2*maxKeyWireBytes+128 {
		return PublicKey{}
	}
	var wire struct {
		XMLName  xml.Name `xml:"RSAKeyValue"`
		Modulus  []string `xml:"Modulus"`
		Exponent []string `xml:"Exponent"`
	}
	if readXMLDocument(value, &wire, defaultSegments) != nil || len(wire.Modulus) != 1 || len(wire.Exponent) > 1 {
		return PublicKey{}
	}
	key := PublicKey{Modulus: wire.Modulus[0]}
	if len(wire.Exponent) == 1 {
		key.Exponent = wire.Exponent[0]
	}
	return key
}

func parseModerationSubject(subject, timestamp string, now time.Time) *Moderation {
	command, target, _ := strings.Cut(strings.TrimSpace(subject), " ")
	command = strings.ToLower(command)
	if command != "delete" && command != "dispose" && command != "remove" {
		return nil
	}
	// A DISPOSE subject can include the original title after the message ID.
	target, _, _ = strings.Cut(target, " - ")
	target, err := NormalizeMessageID(target)
	if err != nil {
		return nil
	}
	// The domain contains the authenticated command time. The separate
	// NNTP Date field is not covered by the signature.
	postedAt := unixPostingTime(timestamp)
	if postedAt.IsZero() || postedAt.Unix() <= 0 || postedAt.After(now.Add(maxFutureOffset)) {
		return nil
	}
	return &Moderation{TargetMessageID: target, Command: command, PostedAt: postedAt}
}

// Spotnet hashes the case-sensitive wire ID, including its angle brackets.
func validProofOfWork(messageID string) bool {
	proof := sha1.Sum([]byte("<" + messageID + ">"))
	return proof[0] == 0 && proof[1] == 0
}

func (p Parser) authenticateModeration(command *Moderation, payload, signature, localPart string, fileSize int64) bool {
	for _, trusted := range p.ModeratorKeys[:min(len(p.ModeratorKeys), maxModeratorKeys)] {
		key := trusted.moderatorKey()
		if verifySignature(payload, signature, key) {
			command.GlobalModerator = true
			command.SignerID, _ = SpotterID(trusted.Modulus)
			command.SignerFingerprint = fingerprint(key)
			return true
		}
	}

	if fileSize != 999 || !validProofOfWork(command.MessageID) {
		return false
	}
	modulus, _, _ := strings.Cut(localPart, ".")
	key := (PublicKey{Modulus: modulus, Exponent: "AQAB"}).rsaKey(p.VerifyLegacyPosterSignatures)
	if !verifySignature(payload, signature, key) {
		return false
	}
	command.SignerID, _ = SpotterID(modulus)
	command.SignerFingerprint = fingerprint(key)
	return true
}
