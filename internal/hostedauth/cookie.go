package hostedauth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
)

const (
	// SessionCookie is the session cookie name. The __Host- prefix forces
	// Secure, Path=/ and no Domain.
	SessionCookie = "__Host-twisty_session"
	flowCookie    = "__Host-twisty_flow"
	// returnCookie remembers a shared-link page a signed-out visitor asked
	// for, so a completed login can go back to it.
	returnCookie = "__Host-twisty_return"
	flowTTL      = 10 * time.Minute
)

// Session is everything the session cookie holds.
type Session struct {
	Sub   string `json:"sub"`
	IAT   int64  `json:"iat"`
	EXP   int64  `json:"exp"`
	Epoch int64  `json:"epoch"`
	// Email is the verified address the user signed in with. It lives only in
	// the encrypted cookie and lets the invite allowlist re-check unpinned
	// entries on every request without any server-side session store.
	Email string `json:"email,omitempty"`
}

// Expiry returns the absolute expiry time.
func (s Session) Expiry() time.Time { return time.Unix(s.EXP, 0) }

type flowState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	EXP      int64  `json:"e"`
}

// keys holds subkeys derived from the single 32-byte cookie key, so one secret
// is configured but sessions and flow cookies never share a key. Account ids use
// their own key (Config.AccountKey) so rotating the cookie key leaves them alone.
type keys struct {
	session cipher.AEAD
	flow    []byte
}

func deriveKeys(master []byte) (*keys, error) {
	if len(master) != 32 {
		return nil, fmt.Errorf("cookie key must be 32 bytes, got %d", len(master))
	}
	derive := func(label string) []byte {
		m := hmac.New(sha256.New, master)
		m.Write([]byte(label))
		return m.Sum(nil)
	}
	block, err := aes.NewCipher(derive("twisty session v1"))
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &keys{session: gcm, flow: derive("twisty flow v1")}, nil
}

// accountID is the opaque, stable id for an account: HMAC(key, iss|sub). It is
// the only account identifier the browser ever sees.
func accountID(key []byte, issuer, sub string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(issuer + "|" + sub))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (k *keys) sealSession(s Session) (string, error) {
	plain, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, k.session.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(k.session.Seal(nonce, nonce, plain, []byte(SessionCookie))), nil
}

func (k *keys) openSession(value string, now time.Time) (Session, error) {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(raw) < k.session.NonceSize() {
		return Session{}, errors.New("malformed session")
	}
	n := k.session.NonceSize()
	plain, err := k.session.Open(nil, raw[:n], raw[n:], []byte(SessionCookie))
	if err != nil {
		return Session{}, errors.New("invalid session")
	}
	var s Session
	if err := json.Unmarshal(plain, &s); err != nil {
		return Session{}, errors.New("invalid session")
	}
	if !now.Before(s.Expiry()) {
		return Session{}, errors.New("session expired")
	}
	return s, nil
}

func (k *keys) signFlow(f flowState) (string, error) {
	body, err := json.Marshal(f)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding.EncodeToString(body)
	return enc + "." + base64.RawURLEncoding.EncodeToString(k.mac(enc)), nil
}

func (k *keys) openFlow(value string, now time.Time) (flowState, error) {
	var f flowState
	for i := len(value) - 1; i >= 0; i-- {
		if value[i] != '.' {
			continue
		}
		sig, err := base64.RawURLEncoding.DecodeString(value[i+1:])
		if err != nil || !hmac.Equal(sig, k.mac(value[:i])) {
			break
		}
		body, err := base64.RawURLEncoding.DecodeString(value[:i])
		if err != nil || json.Unmarshal(body, &f) != nil {
			break
		}
		if !now.Before(time.Unix(f.EXP, 0)) {
			return flowState{}, errors.New("login attempt expired")
		}
		return f, nil
	}
	return flowState{}, errors.New("invalid login cookie")
}

func (k *keys) mac(s string) []byte {
	m := hmac.New(sha256.New, k.flow)
	m.Write([]byte(s))
	return m.Sum(nil)
}

func randomString() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// sharedLinkPath matches /r/<id>, the only page a login returns to besides
// SuccessRedirect. The id is 22 URL-safe base64 characters.
var sharedLinkPath = regexp.MustCompile(`^/r/[A-Za-z0-9_-]{22}$`)
