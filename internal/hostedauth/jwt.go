package hostedauth

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

// discovery is the subset of the OIDC discovery document we use.
type discovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// issuerClient fetches discovery and keys lazily and caches them.
type issuerClient struct {
	issuer string
	http   *http.Client

	mu   sync.Mutex
	disc *discovery
	keys map[string]*rsa.PublicKey
	at   time.Time
}

func (c *issuerClient) getJSON(ctx context.Context, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: status %d", url, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

func (c *issuerClient) discovery(ctx context.Context) (*discovery, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.disc != nil {
		return c.disc, nil
	}
	var d discovery
	if err := c.getJSON(ctx, strings.TrimRight(c.issuer, "/")+"/.well-known/openid-configuration", &d); err != nil {
		return nil, fmt.Errorf("oidc discovery: %w", err)
	}
	if d.Issuer != c.issuer {
		return nil, fmt.Errorf("oidc discovery: issuer %q does not match configured %q", d.Issuer, c.issuer)
	}
	if d.AuthorizationEndpoint == "" || d.TokenEndpoint == "" || d.JWKSURI == "" {
		return nil, errors.New("oidc discovery: incomplete document")
	}
	c.disc = &d
	return c.disc, nil
}

// key returns the signing key for kid, refetching the JWKS at most once a
// minute when the kid is unknown (key rotation).
func (c *issuerClient) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	d, err := c.discovery(ctx)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if k, ok := c.keys[kid]; ok {
		return k, nil
	}
	if c.keys != nil && time.Since(c.at) < time.Minute {
		return nil, fmt.Errorf("unknown signing key %q", kid)
	}
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := c.getJSON(ctx, d.JWKSURI, &set); err != nil {
		return nil, fmt.Errorf("fetch jwks: %w", err)
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	c.keys, c.at = keys, time.Now()
	if k, ok := keys[kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("unknown signing key %q", kid)
}

// verifyIDToken checks signature (RS256 only), iss, aud, exp and nonce and
// returns the claims.
func (c *issuerClient) verifyIDToken(ctx context.Context, token, clientID, nonce string, now time.Time) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed id token")
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := decodeSegment(parts[0], &header); err != nil {
		return nil, errors.New("malformed id token header")
	}
	if header.Alg != "RS256" {
		return nil, fmt.Errorf("unsupported id token alg %q", header.Alg)
	}
	pub, err := c.key(ctx, header.Kid)
	if err != nil {
		return nil, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, errors.New("malformed id token signature")
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
		return nil, errors.New("id token signature invalid")
	}
	var claims map[string]any
	if err := decodeSegment(parts[1], &claims); err != nil {
		return nil, errors.New("malformed id token claims")
	}
	if iss, _ := claims["iss"].(string); iss != c.issuer {
		return nil, fmt.Errorf("id token issuer %q mismatch", iss)
	}
	if !audienceMatches(claims["aud"], clientID) {
		return nil, errors.New("id token audience mismatch")
	}
	exp, ok := claims["exp"].(float64)
	if !ok || !now.Before(time.Unix(int64(exp), 0)) {
		return nil, errors.New("id token expired")
	}
	if got, _ := claims["nonce"].(string); got == "" || got != nonce {
		return nil, errors.New("id token nonce mismatch")
	}
	return claims, nil
}

func audienceMatches(aud any, clientID string) bool {
	switch v := aud.(type) {
	case string:
		return v == clientID
	case []any:
		if len(v) != 1 {
			// Multi-audience tokens need azp handling; reject rather than guess.
			return false
		}
		s, _ := v[0].(string)
		return s == clientID
	}
	return false
}

func decodeSegment(seg string, out any) error {
	b, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}
