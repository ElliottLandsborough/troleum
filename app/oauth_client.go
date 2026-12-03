// OAuthClient calls the Fuel Finder API with a client-credentials token,
// refreshing it as needed, and counts requests for /api/stats and logs.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sync"
	"time"
)

type tokenData struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
}

type tokenResponse struct {
	Success bool      `json:"success"`
	Data    tokenData `json:"data"`
	Message string    `json:"message"`
}

type OAuthClient struct {
	httpClient   *http.Client
	tokenURL     string
	clientID     string
	clientSecret string
	scope        string

	token     *tokenData
	expiresAt time.Time
	// refreshWindow is how long before expiresAt the token is renewed. Zero
	// means tokenEarlyRefreshWindow.
	refreshWindow time.Duration
	mu            sync.Mutex

	statsMu            sync.Mutex
	statsStartedAt     time.Time
	statsTotalRequests int
	stats2xxCount      int
	stats4xxCount      int
	stats5xxCount      int
	statsNetworkErrors int
	stats401Count      int
	stats403Count      int
	statsInFlight      int
	statsPeakInFlight  int

	govAPIEnabled bool

	// requestSlot holds one token while a request to the gov API is in
	// flight, because the API allows only one concurrent request per client.
	requestSlot     chan struct{}
	requestSlotOnce sync.Once
}

// A token is renewed this long before it expires, or halfway through its
// lifetime if that is sooner (so a short-lived token is not renewed on every
// request).
const tokenEarlyRefreshWindow = 10 * time.Minute

// defaultTokenLifetime is assumed when the token response has no usable
// expires_in. If the token stops working sooner, the 401 path renews it.
const defaultTokenLifetime = time.Hour

// govAPIRateLimitPerMinute is the Fuel Finder live API limit per client. The
// API also allows only one concurrent request per client (see send).
const govAPIRateLimitPerMinute = 100.0

// maxGovAPIResponseBytes caps how much of a gov API response is read into
// memory. A full page is about 45 KB today.
const maxGovAPIResponseBytes = 10 << 20 // 10 MiB

type govAPIStatsSnapshot struct {
	StartedAt     time.Time
	TotalRequests int
	Status2xx     int
	Status4xx     int
	Status5xx     int
	NetworkErrors int
	Status401     int
	Status403     int
	InFlight      int
	PeakInFlight  int
}

var (
	activeOAuthClientMu sync.RWMutex
	activeOAuthClient   *OAuthClient
)

func setActiveOAuthClient(client *OAuthClient) {
	activeOAuthClientMu.Lock()
	activeOAuthClient = client
	activeOAuthClientMu.Unlock()
}

func getGovAPIStatsSnapshot() (govAPIStatsSnapshot, bool) {
	activeOAuthClientMu.RLock()
	client := activeOAuthClient
	activeOAuthClientMu.RUnlock()

	if client == nil {
		return govAPIStatsSnapshot{}, false
	}

	return client.snapshotGovAPIStats(), true
}

// newOAuthClient returns a client for the gov API. With govAPIEnabled false
// every request fails without touching the network.
func newOAuthClient(tokenURL, clientID, clientSecret, scope string, govAPIEnabled bool) *OAuthClient {
	return &OAuthClient{
		httpClient:     &http.Client{Timeout: 120 * time.Second},
		tokenURL:       tokenURL,
		clientID:       clientID,
		clientSecret:   clientSecret,
		scope:          scope,
		statsStartedAt: time.Now(),
		govAPIEnabled:  govAPIEnabled,
	}
}

func (c *OAuthClient) recordGovAPIRequestStart() {
	c.statsMu.Lock()
	defer c.statsMu.Unlock()

	if c.statsStartedAt.IsZero() {
		c.statsStartedAt = time.Now()
	}

	c.statsTotalRequests++
	c.statsInFlight++
	if c.statsInFlight > c.statsPeakInFlight {
		c.statsPeakInFlight = c.statsInFlight
	}
}

func (c *OAuthClient) recordGovAPIRequestResult(statusCode int, err error) {
	c.statsMu.Lock()
	defer c.statsMu.Unlock()

	if c.statsInFlight > 0 {
		c.statsInFlight--
	}

	if err != nil {
		c.statsNetworkErrors++
		return
	}

	switch {
	case statusCode >= 200 && statusCode <= 299:
		c.stats2xxCount++
	case statusCode >= 400 && statusCode <= 499:
		c.stats4xxCount++
	case statusCode >= 500 && statusCode <= 599:
		c.stats5xxCount++
	}

	if statusCode == http.StatusUnauthorized {
		c.stats401Count++
	}
	if statusCode == http.StatusForbidden {
		c.stats403Count++
	}
}

func (c *OAuthClient) snapshotGovAPIStats() govAPIStatsSnapshot {
	c.statsMu.Lock()
	defer c.statsMu.Unlock()

	return govAPIStatsSnapshot{
		StartedAt:     c.statsStartedAt,
		TotalRequests: c.statsTotalRequests,
		Status2xx:     c.stats2xxCount,
		Status4xx:     c.stats4xxCount,
		Status5xx:     c.stats5xxCount,
		NetworkErrors: c.statsNetworkErrors,
		Status401:     c.stats401Count,
		Status403:     c.stats403Count,
		InFlight:      c.statsInFlight,
		PeakInFlight:  c.statsPeakInFlight,
	}
}

func startGovAPIStatsLogger(ctx context.Context, client *OAuthClient, interval time.Duration) {
	if client == nil || interval <= 0 {
		return
	}

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		lastLogAt := time.Now()
		lastTotal := 0

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				snapshot := client.snapshotGovAPIStats()
				now := time.Now()

				intervalDuration := now.Sub(lastLogAt)
				intervalRequests := snapshot.TotalRequests - lastTotal
				intervalRPM := 0.0
				if intervalDuration > 0 {
					intervalRPM = float64(intervalRequests) / intervalDuration.Minutes()
				}

				lifetimeDuration := now.Sub(snapshot.StartedAt)
				lifetimeRPM := 0.0
				if lifetimeDuration > 0 {
					lifetimeRPM = float64(snapshot.TotalRequests) / lifetimeDuration.Minutes()
				}

				percentOfLimit := (intervalRPM / govAPIRateLimitPerMinute) * 100.0
				if percentOfLimit < 0 {
					percentOfLimit = 0
				}

				log.Printf(
					"[RATE] Gov API usage over last %v: %d request(s), avg %.2f req/min (%.1f%% of %.0f req/min limit), lifetime avg %.2f req/min, in_flight=%d peak_in_flight=%d, responses 2xx=%d 4xx=%d 5xx=%d net_err=%d 401=%d 403=%d",
					intervalDuration.Round(time.Second),
					intervalRequests,
					intervalRPM,
					percentOfLimit,
					govAPIRateLimitPerMinute,
					lifetimeRPM,
					snapshot.InFlight,
					snapshot.PeakInFlight,
					snapshot.Status2xx,
					snapshot.Status4xx,
					snapshot.Status5xx,
					snapshot.NetworkErrors,
					snapshot.Status401,
					snapshot.Status403,
				)

				lastLogAt = now
				lastTotal = snapshot.TotalRequests
			}
		}
	}()
}

// Do sends req with a valid access token, getting or renewing the token as
// needed. On a 401 it renews the token and retries once.
func (c *OAuthClient) Do(req *http.Request) (*http.Response, error) {
	if !c.govAPIEnabled {
		log.Printf("[GOVAPI] Skipping API call to %s %s because GOVAPI_ENABLED is false or unset", req.Method, req.URL.String())
		return nil, fmt.Errorf("GOVAPI_ENABLED: all GOVAPI calls are disabled")
	}

	log.Printf("[AUTH] Preparing authenticated request: %s %s", req.Method, req.URL.String())

	token, err := c.getValidToken(req.Context(), false)
	if err != nil {
		log.Printf("[AUTH] Failed to get valid token for request %s %s: %v", req.Method, req.URL.String(), err)
		return nil, err
	}

	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.send(req)
	if err != nil {
		return nil, err
	}

	// Only 401 means the token was not accepted. 403 means the client is not
	// allowed, which a new token will not fix.
	if resp.StatusCode != http.StatusUnauthorized {
		return resp, nil
	}

	log.Printf("[AUTH] Received 401 for %s %s, forcing token refresh and retrying once", req.Method, req.URL.String())
	resp.Body.Close()

	refreshedToken, refreshErr := c.getValidToken(req.Context(), true)
	if refreshErr != nil {
		log.Printf("[AUTH] Forced refresh after 401 failed for %s %s: %v", req.Method, req.URL.String(), refreshErr)
		return nil, refreshErr
	}

	retryReq := req.Clone(req.Context())
	retryReq.Header.Set("Authorization", "Bearer "+refreshedToken)

	retryResp, retryErr := c.send(retryReq)
	if retryErr != nil {
		log.Printf("[AUTH] Retry after forced refresh failed for %s %s: %v", req.Method, req.URL.String(), retryErr)
		return nil, retryErr
	}
	if retryResp.StatusCode == http.StatusUnauthorized {
		log.Printf("[AUTH] Retry after forced refresh still returned 401 for %s %s", req.Method, req.URL.String())
	}

	return retryResp, nil
}

// send makes one HTTP request to the gov API, holding the client's single
// request slot until the response body has been fully read, so that page
// fetches, token requests and 401 retries never overlap. The returned
// response's body is an in-memory copy. A body over maxGovAPIResponseBytes is
// an error.
func (c *OAuthClient) send(req *http.Request) (*http.Response, error) {
	c.requestSlotOnce.Do(func() { c.requestSlot = make(chan struct{}, 1) })
	select {
	case c.requestSlot <- struct{}{}:
	case <-req.Context().Done():
		return nil, req.Context().Err()
	}
	defer func() { <-c.requestSlot }()

	c.recordGovAPIRequestStart()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		c.recordGovAPIRequestResult(0, err)
		return nil, err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxGovAPIResponseBytes+1))
	resp.Body.Close()
	if err == nil && len(body) > maxGovAPIResponseBytes {
		err = fmt.Errorf("response body is over %d bytes (status %d)", maxGovAPIResponseBytes, resp.StatusCode)
	}
	if err != nil {
		c.recordGovAPIRequestResult(0, err)
		return nil, fmt.Errorf("reading response body: %w", err)
	}
	c.recordGovAPIRequestResult(resp.StatusCode, nil)
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

// getValidToken returns a cached token, refreshing it when it is close to
// expiry or when forceRefresh is set. ctx cancels any token request.
func (c *OAuthClient) getValidToken(ctx context.Context, forceRefresh bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// If token exists and is not close to expiring, reuse it
	window := c.refreshWindow
	if window <= 0 {
		window = tokenEarlyRefreshWindow
	}
	if !forceRefresh && c.token != nil && time.Now().Before(c.expiresAt.Add(-window)) {
		log.Printf("[AUTH] Reusing cached access token (expires in %v)", time.Until(c.expiresAt).Round(time.Second))
		return c.token.AccessToken, nil
	}

	if forceRefresh {
		log.Printf("[AUTH] Forced token refresh requested")
	}

	if c.token != nil && c.token.RefreshToken != "" {
		log.Printf("[AUTH] Access token expired/expiring, attempting refresh token flow")
		if err := c.refreshToken(ctx); err == nil {
			log.Printf("[AUTH] Refresh token flow succeeded")
			return c.token.AccessToken, nil
		}
		// Forget the rejected refresh token so later renewals go straight to
		// client credentials instead of failing here first every time.
		c.token.RefreshToken = ""
		log.Printf("[AUTH] Refresh token flow failed, discarding refresh token and falling back to client credentials flow")
	}

	// Fallback to client credentials flow
	log.Printf("[AUTH] Requesting new access token via client credentials flow")
	if err := c.fetchToken(ctx); err != nil {
		log.Printf("[AUTH] Client credentials token request failed: %v", err)
		return "", err
	}
	log.Printf("[AUTH] Client credentials token request succeeded")

	return c.token.AccessToken, nil
}

// fetchToken gets a new token with the client credentials grant.
func (c *OAuthClient) fetchToken(ctx context.Context) error {
	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	form.Set("client_id", c.clientID)
	form.Set("client_secret", c.clientSecret)
	form.Set("scope", c.scope)

	return c.requestToken(ctx, form)
}

// refreshToken renews the token with the refresh token grant.
func (c *OAuthClient) refreshToken(ctx context.Context) error {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", c.token.RefreshToken)
	form.Set("client_id", c.clientID)
	form.Set("client_secret", c.clientSecret)

	return c.requestToken(ctx, form)
}

// requestToken posts form to the token endpoint and stores the token it
// returns.
func (c *OAuthClient) requestToken(ctx context.Context, form url.Values) error {
	grantType := form.Get("grant_type")
	if grantType == "" {
		grantType = "unknown"
	}
	log.Printf("[AUTH] Requesting token from token endpoint using grant_type=%s", grantType)

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		c.tokenURL,
		bytes.NewBufferString(form.Encode()),
	)
	if err != nil {
		log.Printf("[AUTH] Failed to build token request (grant_type=%s): %v", grantType, err)
		return err
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.send(req)
	if err != nil {
		log.Printf("[AUTH] Token endpoint request failed (grant_type=%s): %v", grantType, err)
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		log.Printf("[AUTH] Token endpoint returned non-200 status=%d (grant_type=%s)", resp.StatusCode, grantType)
		if isMaintenancePage(body) {
			log.Printf("[AUTH] Token endpoint appears to be under maintenance (status %d)", resp.StatusCode)
			return fmt.Errorf("token endpoint under maintenance")
		}
		return fmt.Errorf("token request failed: %s", bodyPreview(body))
	}

	var envelope tokenResponse
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		log.Printf("[AUTH] Failed to decode token response JSON (grant_type=%s): %v", grantType, err)
		return err
	}

	if !envelope.Success {
		log.Printf("[AUTH] Token endpoint returned success=false (grant_type=%s): %s", grantType, envelope.Message)
		return fmt.Errorf("token error: %s", envelope.Message)
	}

	if envelope.Data.AccessToken == "" {
		log.Printf("[AUTH] Token endpoint returned success without an access_token (grant_type=%s)", grantType)
		return errors.New("token response has no access_token")
	}

	// A refresh response may leave out refresh_token, meaning the current
	// one stays valid (RFC 6749 section 6): keep it rather than lose it.
	if envelope.Data.RefreshToken == "" && grantType == "refresh_token" && c.token != nil {
		envelope.Data.RefreshToken = c.token.RefreshToken
	}

	c.token = &envelope.Data
	lifetime := time.Duration(c.token.ExpiresIn) * time.Second
	if lifetime <= 0 {
		log.Printf("[AUTH] Token response has no usable expires_in (%d), assuming %v", c.token.ExpiresIn, defaultTokenLifetime)
		lifetime = defaultTokenLifetime
	}
	c.expiresAt = time.Now().Add(lifetime)
	c.refreshWindow = min(tokenEarlyRefreshWindow, lifetime/2)
	log.Printf("[AUTH] Token updated (grant_type=%s, expires in %v, has_refresh_token=%t)", grantType, time.Until(c.expiresAt).Round(time.Second), c.token.RefreshToken != "")

	return nil
}
