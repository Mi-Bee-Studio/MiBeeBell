// Package secret encrypts channel credentials at rest (data-model.md §4).
//
// Format: enc:<base64(nonce || ciphertext+tag)>, AES-256-GCM. The master
// key lives in config.yaml (crypto.key, base64 of 32 bytes) and can be
// overridden with the MIBEEBELL_KEY environment variable. Values without
// the enc: prefix are plaintext and pass through untouched, so existing
// databases keep working until `mibee-bell encrypt-config` migrates them.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"sort"
)

// Prefix marks an encrypted value.
const Prefix = "enc:"

// SensitiveKeys are the credential-ish keys inside a channel's config map
// (mirrors the API mask list): encrypt-on-write applies to these only.
// Decryption is prefix-driven, so any manually encrypted key still reads
// back correctly.
// "devices" carries "<id>:<credential>" pairs for the scout channel — the
// credential half must be encrypted at rest like any other channel secret.
// "accounts_json" (#72) is the smtp pool blob; it embeds per-mailbox
// passwords, so the whole field encrypts at rest.
var SensitiveKeys = []string{"key", "token", "secret", "password", "secret_key", "bot_token", "auth_token", "access_key_secret", "user", "webhook", "url", "devices", "accounts_json"}

var sensitive = map[string]bool{}

func init() {
	for _, k := range SensitiveKeys {
		sensitive[k] = true
	}
}

// IsSensitive reports whether a channel config / override key holds a
// credential and must be encrypted at rest and masked in API responses.
func IsSensitive(k string) bool { return sensitive[k] }

// MaskSentinel marks a credential whose real value is withheld from an API
// response; echoing it back on PUT means "keep the stored value".
const MaskSentinel = "***"

// MaskConfig blanks every SensitiveKeys value in a channel config JSON blob
// for API responses. Non-string / malformed JSON is passed through untouched.
func MaskConfig(cfgJSON string) string {
	m, ok := parseConfig(cfgJSON)
	if !ok {
		return cfgJSON
	}
	for k, v := range m {
		if sensitive[k] && v != "" {
			m[k] = MaskSentinel
		}
	}
	out, err := json.Marshal(m)
	if err != nil {
		return cfgJSON
	}
	return string(out)
}

// Cipher is an AES-256-GCM encryptor for short secret strings.
type Cipher struct{ aead cipher.AEAD }

// NewKey returns 32 fresh random bytes (256-bit AES key material).
func NewKey() []byte {
	b := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return b
}

// New builds a Cipher from raw 32-byte key material.
func New(key []byte) (*Cipher, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("secret: key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secret: new cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secret: new gcm: %w", err)
	}
	return &Cipher{aead: aead}, nil
}

// FromBase64 builds a Cipher from a base64-encoded 32-byte key.
func FromBase64(s string) (*Cipher, error) {
	key, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("secret: crypto.key is not valid base64: %w", err)
	}
	return New(key)
}

// Encrypt seals a plaintext into enc:<base64(nonce||ciphertext)>.
func (c *Cipher) Encrypt(plain string) string {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	sealed := c.aead.Seal(nil, nonce, []byte(plain), nil)
	buf := make([]byte, 0, len(nonce)+len(sealed))
	buf = append(buf, nonce...)
	buf = append(buf, sealed...)
	return Prefix + base64.StdEncoding.EncodeToString(buf)
}

// Decrypt opens an enc: value. Plaintext (prefix-free) values return
// unchanged, which keeps non-credential fields and legacy rows readable.
func (c *Cipher) Decrypt(v string) (string, error) {
	if len(v) < len(Prefix) || v[:len(Prefix)] != Prefix {
		return v, nil
	}
	raw, err := base64.StdEncoding.DecodeString(v[len(Prefix):])
	if err != nil {
		return "", fmt.Errorf("secret: enc: value is not valid base64 (wrong crypto.key?): %w", err)
	}
	ns := c.aead.NonceSize()
	if len(raw) < ns+1 {
		return "", fmt.Errorf("secret: enc: value too short (wrong crypto.key?)")
	}
	plain, err := c.aead.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", fmt.Errorf("secret: decrypt failed — wrong crypto.key for this value: %w", err)
	}
	return string(plain), nil
}

// EncryptConfig encrypts the SensitiveKeys values of a channel config JSON
// blob. Already-encrypted (enc:-prefixed) values, non-sensitive keys and
// unparsable JSON pass through unchanged, making the call idempotent.
func (c *Cipher) EncryptConfig(cfgJSON string) string {
	m, ok := parseConfig(cfgJSON)
	if !ok {
		return cfgJSON
	}
	for _, k := range sortedKeys(m) {
		if sensitive[k] && m[k] != "" && !isEnc(m[k]) {
			m[k] = c.Encrypt(m[k])
		}
	}
	out, err := json.Marshal(m)
	if err != nil {
		return cfgJSON
	}
	return string(out)
}

// DecryptConfig reverses EncryptConfig: every enc:-prefixed value is
// decrypted regardless of key name (self-describing values).
func (c *Cipher) DecryptConfig(cfgJSON string) (string, error) {
	m, ok := parseConfig(cfgJSON)
	if !ok {
		return cfgJSON, nil
	}
	changed := false
	for k, v := range m {
		if !isEnc(v) {
			continue
		}
		plain, err := c.Decrypt(v)
		if err != nil {
			return "", fmt.Errorf("channel credential %q: %w", k, err)
		}
		m[k] = plain
		changed = true
	}
	if !changed {
		return cfgJSON, nil
	}
	out, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("secret: re-marshal config: %w", err)
	}
	return string(out), nil
}

func isEnc(v string) bool { return len(v) > len(Prefix) && v[:len(Prefix)] == Prefix }

func parseConfig(cfgJSON string) (map[string]string, bool) {
	var m map[string]string
	if json.Unmarshal([]byte(cfgJSON), &m) != nil || m == nil {
		return nil, false
	}
	return m, true
}

func sortedKeys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// IsEnc reports whether a stored value is ciphertext (enc: prefixed).
func IsEnc(v string) bool { return isEnc(v) }

// ResolveEnc decrypts an enc:-prefixed value with the cipher; plaintext
// passes through untouched. name is used in error messages ("mqtt
// password", "ingest.email.password", …). A ciphertext without a cipher
// is an error — ciphertext must never be used as if it were the secret.
func ResolveEnc(v, name string, c *Cipher) (string, error) {
	if !IsEnc(v) {
		return v, nil
	}
	if c == nil {
		return "", fmt.Errorf("%s is enc:-encrypted but crypto.key is not configured", name)
	}
	out, err := c.Decrypt(v)
	if err != nil {
		return "", fmt.Errorf("%s decrypt: %w", name, err)
	}
	return out, nil
}
