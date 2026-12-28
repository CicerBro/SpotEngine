//go:build (linux && !android) || (darwin && !ios)

package spotnet

import (
	"crypto/fips140"
	"crypto/rsa"
	"crypto/x509"
	"runtime"

	"github.com/ebitengine/purego"
)

// Only the public-key and one-shot verification APIs are bound. OpenSSL
// selects its own providers and applies its normal signature policy.
type openssl struct {
	decodeKey   func(uintptr, **byte, int) uintptr
	freeKey     func(uintptr)
	newContext  func() uintptr
	freeContext func(uintptr)
	initVerify  func(uintptr, uintptr, string, uintptr, uintptr, uintptr, uintptr) int32
	verify      func(uintptr, []byte, int, []byte, int) int32
	clearError  func()
}

func loadLegacyVerifier() legacyVerifyFunc {
	if fips140.Enabled() {
		return nil
	}
	libraries := []string{"libcrypto.so.3", "libcrypto.so.4"}
	if runtime.GOOS == "darwin" {
		libraries = []string{"/opt/homebrew/opt/openssl/lib/libcrypto.dylib", "/usr/local/opt/openssl/lib/libcrypto.dylib"}
	}
	for _, name := range libraries {
		handle, err := purego.Dlopen(name, purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			continue
		}
		var api openssl
		for symbol, target := range map[string]any{
			"d2i_PUBKEY":              &api.decodeKey,
			"EVP_PKEY_free":           &api.freeKey,
			"EVP_MD_CTX_new":          &api.newContext,
			"EVP_MD_CTX_free":         &api.freeContext,
			"EVP_DigestVerifyInit_ex": &api.initVerify,
			"EVP_DigestVerify":        &api.verify,
			"ERR_clear_error":         &api.clearError,
		} {
			addr, err := purego.Dlsym(handle, symbol)
			if err != nil {
				_ = purego.Dlclose(handle)
				return nil
			}
			purego.RegisterFunc(target, addr)
		}
		return api.verifySignature
	}
	return nil
}

func (api *openssl) verifySignature(key *rsa.PublicKey, signature, payload []byte) bool {
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		return false
	}

	// OpenSSL's error queue is local to the calling OS thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer api.clearError()
	cursor := &der[0]
	var pin runtime.Pinner
	pin.Pin(cursor)
	public := api.decodeKey(0, &cursor, len(der))
	pin.Unpin()
	if public == 0 {
		return false
	}
	defer api.freeKey(public)
	ctx := api.newContext()
	if ctx == 0 {
		return false
	}
	defer api.freeContext(ctx)
	return api.initVerify(ctx, 0, "SHA1", 0, 0, public, 0) == 1 &&
		api.verify(ctx, signature, len(signature), payload, len(payload)) == 1
}
