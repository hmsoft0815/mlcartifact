// Copyright (c) 2026 Michael Lechner. All rights reserved.

package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// HTTPValidatorConfig specifies configuration for HTTP-based token validation.
type HTTPValidatorConfig struct {
	// Endpoint is the HTTP URL to query for token validation.
	// Examples:
	//   - mlcauth: "http://127.0.0.1:8080/auth/forward?svc=mlcartifact"
	//   - Supabase: "https://<project-ref>.supabase.co/auth/v1/user"
	Endpoint string

	// ExtraHeaders are additional static headers sent with every validation request
	// (e.g. "apikey: <supabase-anon-key>").
	ExtraHeaders map[string]string

	// ServiceName is the service a JSON UserInfo response (Supabase, OIDC) must list
	// in app_metadata.services; a user without it is rejected. Empty disables the
	// check. Header-based forward-auth endpoints (mlcauth) decide this themselves.
	ServiceName string

	// CacheTTL defines how long a successful token validation is cached in memory.
	// Zero or negative values fall back to 60 seconds.
	CacheTTL time.Duration

	// Client is the HTTP client used to perform validation requests.
	// If nil, a default client with a 10-second timeout is used.
	Client *http.Client
}

type cachedAuthEntry struct {
	identity  *AuthIdentity
	expiresAt time.Time
}

// HTTPTokenValidator validates bearer tokens against an external HTTP endpoint.
// It natively supports both header-based Forward-Auth (such as mlcauth) and JSON-based
// UserInfo/token-check endpoints (such as Supabase).
type HTTPTokenValidator struct {
	endpoint     string
	extraHeaders map[string]string
	serviceName  string
	cacheTTL     time.Duration
	client       *http.Client
	cache        sync.Map // string (sha256 hex) -> cachedAuthEntry
	lastSweep    atomic.Int64
}

// NewHTTPTokenValidator initializes a new HTTPTokenValidator.
func NewHTTPTokenValidator(cfg HTTPValidatorConfig) *HTTPTokenValidator {
	client := cfg.Client
	if client == nil {
		client = &http.Client{
			Timeout: 10 * time.Second,
		}
	}

	ttl := cfg.CacheTTL
	if ttl <= 0 {
		ttl = 60 * time.Second
	}

	return &HTTPTokenValidator{
		endpoint:     cfg.Endpoint,
		extraHeaders: cfg.ExtraHeaders,
		serviceName:  cfg.ServiceName,
		cacheTTL:     ttl,
		client:       client,
	}
}

// ValidateToken sends the token to the configured HTTP endpoint and extracts the caller identity.
func (v *HTTPTokenValidator) ValidateToken(ctx context.Context, token string) (*AuthIdentity, error) {
	if token == "" {
		return nil, ErrUnauthenticated
	}

	// 1. Check in-memory cache
	cacheKey := hashToken(token)
	if val, ok := v.cache.Load(cacheKey); ok {
		entry := val.(cachedAuthEntry)
		if time.Now().Before(entry.expiresAt) {
			return entry.identity, nil
		}
		v.cache.Delete(cacheKey)
	}

	// 2. Build HTTP request
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create auth request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+token)
	for k, val := range v.extraHeaders {
		req.Header.Set(k, val)
	}

	// 3. Execute request
	resp, err := v.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("auth endpoint call failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// 4. Handle response status
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, ErrUnauthenticated
	}
	if resp.StatusCode == http.StatusForbidden {
		return nil, ErrForbidden
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("auth endpoint returned unexpected status: %d", resp.StatusCode)
	}

	// 5. Identity extraction: header mode first, JSON body as fallback
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20)) // 1 MB limit
	identity, err := v.identityFromResponse(resp.Header, bodyBytes)
	if err != nil {
		return nil, err
	}

	// 6. Cache and return
	v.sweepExpired()
	v.cache.Store(cacheKey, cachedAuthEntry{
		identity:  identity,
		expiresAt: time.Now().Add(v.cacheTTL),
	})

	return identity, nil
}

// identityFromResponse builds the caller identity from a 200 response.
//
// Mode A (forward-auth: mlcauth, Traefik, Caddy): the identity is in response
// headers and the endpoint has already decided on service access.
//
// Mode B (UserInfo: Supabase, OAuth2): the identity is in the JSON body, and a
// configured service name must be listed in app_metadata.services.
//
// A response that names no user is rejected: without a verified user ID the
// caller could pick any user scope.
func (v *HTTPTokenValidator) identityFromResponse(header http.Header, body []byte) (*AuthIdentity, error) {
	identity := &AuthIdentity{
		UserID:   firstNonEmpty(header.Get("X-User-ID"), header.Get("X-Auth-Subject")),
		Email:    header.Get("X-User-Email"),
		TenantID: header.Get("X-User-Tenant"),
	}
	if role := header.Get("X-User-Role"); role != "" {
		identity.Roles = []string{role}
	}
	headerMode := identity.UserID != ""

	var doc userInfoDoc
	if len(body) > 0 && json.Unmarshal(body, &doc) == nil {
		if identity.UserID == "" {
			identity.UserID = firstNonEmpty(doc.ID, doc.Sub)
		}
		if identity.Email == "" {
			identity.Email = doc.Email
		}
		if len(identity.Roles) == 0 && doc.Role != "" {
			identity.Roles = append(identity.Roles, doc.Role)
		}
		identity.Roles = append(identity.Roles, doc.AppMetadata.Roles...)
		identity.Services = append(identity.Services, doc.AppMetadata.Services...)
	}

	if identity.UserID == "" {
		return nil, fmt.Errorf("%w: auth endpoint returned no user id", ErrUnauthenticated)
	}
	if !headerMode && v.serviceName != "" && !containsFold(identity.Services, v.serviceName) {
		return nil, ErrForbidden
	}
	return identity, nil
}

// userInfoDoc is the part of a UserInfo response (Supabase /auth/v1/user,
// OIDC) the validator reads.
type userInfoDoc struct {
	ID          string `json:"id"`
	Sub         string `json:"sub"`
	Email       string `json:"email"`
	Role        string `json:"role"`
	AppMetadata struct {
		Services []string `json:"services"`
		Roles    []string `json:"roles"`
	} `json:"app_metadata"`
}

// sweepExpired drops expired cache entries, at most once per TTL, so tokens
// that are never presented again do not accumulate.
func (v *HTTPTokenValidator) sweepExpired() {
	now := time.Now()
	last := v.lastSweep.Load()
	if now.UnixNano()-last < int64(v.cacheTTL) || !v.lastSweep.CompareAndSwap(last, now.UnixNano()) {
		return
	}
	v.cache.Range(func(key, val any) bool {
		if now.After(val.(cachedAuthEntry).expiresAt) {
			v.cache.Delete(key)
		}
		return true
	})
}

func firstNonEmpty(values ...string) string {
	for _, s := range values {
		if s != "" {
			return s
		}
	}
	return ""
}

func containsFold(list []string, want string) bool {
	for _, s := range list {
		if strings.EqualFold(s, want) {
			return true
		}
	}
	return false
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}
