package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

type failingReadCloser struct{}

func (failingReadCloser) Read([]byte) (int, error) { return 0, errors.New("read failed") }
func (failingReadCloser) Close() error             { return nil }

func TestNewOAuthClientDefaults(t *testing.T) {
	client := newOAuthClient("https://example.test/token", "id", "secret", "scope", true)
	if client == nil {
		t.Fatal("expected client instance")
	}
	if client.httpClient == nil {
		t.Fatal("expected http client to be initialized")
	}
	if client.httpClient.Timeout != 120*time.Second {
		t.Fatalf("expected timeout 120s, got %v", client.httpClient.Timeout)
	}
	if client.tokenURL != "https://example.test/token" || client.clientID != "id" || client.clientSecret != "secret" || client.scope != "scope" {
		t.Fatal("expected constructor fields to be set")
	}
}

func TestOAuthClientDoUsesCachedToken(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	client := newOAuthClient("https://example.test/token", "id", "secret", "scope", true)
	client.httpClient = srv.Client()
	client.token = &TokenData{AccessToken: "cached-token"}
	client.expiresAt = time.Now().Add(2 * time.Hour)

	req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("building request failed: %v", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Do returned error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected status %d, got %d", http.StatusNoContent, resp.StatusCode)
	}
	if gotAuth != "Bearer cached-token" {
		t.Fatalf("expected Authorization header to use cached token, got %q", gotAuth)
	}
}

func TestRequestTokenScenarios(t *testing.T) {
	t.Run("non-200 response returns error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("bad credentials"))
		}))
		defer srv.Close()

		client := newOAuthClient(srv.URL, "id", "secret", "scope", true)
		err := client.requestToken(context.Background(), url.Values{"grant_type": {"client_credentials"}})
		if err == nil || !strings.Contains(err.Error(), "token request failed") {
			t.Fatalf("expected token request failed error, got %v", err)
		}
	})

	t.Run("non-504 maintenance html still returns maintenance error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("<!DOCTYPE html><html class=\"govuk-template\"><head><title>Maintainance - GOV.UK</title></head></html>"))
		}))
		defer srv.Close()

		client := newOAuthClient(srv.URL, "id", "secret", "scope", true)
		err := client.requestToken(context.Background(), url.Values{"grant_type": {"client_credentials"}})
		if err == nil || !strings.Contains(err.Error(), "under maintenance") {
			t.Fatalf("expected maintenance error, got %v", err)
		}
	})

	t.Run("invalid json returns decode error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{invalid-json"))
		}))
		defer srv.Close()

		client := newOAuthClient(srv.URL, "id", "secret", "scope", true)
		err := client.requestToken(context.Background(), url.Values{"grant_type": {"client_credentials"}})
		if err == nil {
			t.Fatal("expected json decode error")
		}
	})

	t.Run("success false returns token error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":false,"message":"denied"}`))
		}))
		defer srv.Close()

		client := newOAuthClient(srv.URL, "id", "secret", "scope", true)
		err := client.requestToken(context.Background(), url.Values{"grant_type": {"client_credentials"}})
		if err == nil || !strings.Contains(err.Error(), "token error: denied") {
			t.Fatalf("expected token error, got %v", err)
		}
	})

	t.Run("success stores token and expiry", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":true,"data":{"access_token":"new-token","token_type":"Bearer","expires_in":120,"refresh_token":"r1"}}`))
		}))
		defer srv.Close()

		client := newOAuthClient(srv.URL, "id", "secret", "scope", true)
		err := client.requestToken(context.Background(), url.Values{"grant_type": {"client_credentials"}})
		if err != nil {
			t.Fatalf("expected success, got error: %v", err)
		}
		if client.token == nil || client.token.AccessToken != "new-token" {
			t.Fatalf("expected token to be stored, got %#v", client.token)
		}
		if time.Until(client.expiresAt) <= 0 {
			t.Fatal("expected expiresAt to be in the future")
		}
	})
}

func TestGetValidTokenRefreshAndFallback(t *testing.T) {
	t.Run("uses refresh token path", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseForm(); err != nil {
				t.Fatalf("parse form failed: %v", err)
			}
			if r.Form.Get("grant_type") != "refresh_token" {
				t.Fatalf("expected refresh_token grant, got %q", r.Form.Get("grant_type"))
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":true,"data":{"access_token":"refreshed-token","token_type":"Bearer","expires_in":120,"refresh_token":"r2"}}`))
		}))
		defer srv.Close()

		client := newOAuthClient(srv.URL, "id", "secret", "scope", true)
		client.token = &TokenData{AccessToken: "old", RefreshToken: "r1"}
		client.expiresAt = time.Now().Add(-1 * time.Minute)

		tok, err := client.getValidToken(context.Background(), false)
		if err != nil {
			t.Fatalf("getValidToken returned error: %v", err)
		}
		if tok != "refreshed-token" {
			t.Fatalf("expected refreshed token, got %q", tok)
		}
	})

	t.Run("falls back to fetch token when refresh fails", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseForm(); err != nil {
				t.Fatalf("parse form failed: %v", err)
			}
			grant := r.Form.Get("grant_type")
			if grant == "refresh_token" {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("refresh failed"))
				return
			}
			if grant != "client_credentials" {
				t.Fatalf("unexpected grant type %q", grant)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":true,"data":{"access_token":"fetched-token","token_type":"Bearer","expires_in":120,"refresh_token":"r3"}}`))
		}))
		defer srv.Close()

		client := newOAuthClient(srv.URL, "id", "secret", "scope", true)
		client.token = &TokenData{AccessToken: "old", RefreshToken: "r1"}
		client.expiresAt = time.Now().Add(-1 * time.Minute)

		tok, err := client.getValidToken(context.Background(), false)
		if err != nil {
			t.Fatalf("getValidToken returned error: %v", err)
		}
		if tok != "fetched-token" {
			t.Fatalf("expected fetched token fallback, got %q", tok)
		}
	})
}

func TestStartGovAPIStatsLoggerGuardClauses(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startGovAPIStatsLogger(ctx, nil, time.Second)
	startGovAPIStatsLogger(ctx, newOAuthClient("https://example.test/token", "id", "secret", "scope", true), 0)
}

// syncBuffer is a bytes.Buffer that is safe to write from a background
// goroutine (such as a logger) while the test reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestStartGovAPIStatsLoggerEmitsRateLog(t *testing.T) {
	var buf syncBuffer
	originalOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() {
		log.SetOutput(originalOut)
	})

	client := newOAuthClient("https://example.test/token", "id", "secret", "scope", true)
	client.statsMu.Lock()
	client.statsStartedAt = time.Now().Add(-2 * time.Minute)
	client.statsTotalRequests = 12
	client.stats2xxCount = 10
	client.stats4xxCount = 1
	client.stats5xxCount = 1
	client.statsInFlight = 1
	client.statsPeakInFlight = 2
	client.statsMu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	startGovAPIStatsLogger(ctx, client, 5*time.Millisecond)

	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.String(), "[RATE] Gov API usage over last") {
			cancel()
			return
		}
		time.Sleep(5 * time.Millisecond)
	}

	t.Fatal("expected stats logger to emit at least one rate log line")
}

func TestOAuthClientDoRetriesOnUnauthorized(t *testing.T) {
	resourceHits := 0
	authHeaders := make([]string, 0, 2)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if err := r.ParseForm(); err != nil {
				t.Fatalf("parse form failed: %v", err)
			}
			if r.Form.Get("grant_type") != "refresh_token" {
				t.Fatalf("expected refresh_token grant, got %q", r.Form.Get("grant_type"))
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":true,"data":{"access_token":"refreshed-token","token_type":"Bearer","expires_in":120,"refresh_token":"r2"}}`))
		case "/resource":
			resourceHits++
			authHeaders = append(authHeaders, r.Header.Get("Authorization"))
			if resourceHits == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte("unauthorized"))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := newOAuthClient(srv.URL+"/token", "id", "secret", "scope", true)
	client.httpClient = srv.Client()
	client.token = &TokenData{AccessToken: "old-token", RefreshToken: "r1"}
	client.expiresAt = time.Now().Add(time.Hour)

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/resource", nil)
	if err != nil {
		t.Fatalf("building request failed: %v", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Do returned error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status %d after retry, got %d", http.StatusOK, resp.StatusCode)
	}
	if resourceHits != 2 {
		t.Fatalf("expected 2 resource calls (initial + retry), got %d", resourceHits)
	}
	if len(authHeaders) != 2 || authHeaders[0] != "Bearer old-token" || authHeaders[1] != "Bearer refreshed-token" {
		t.Fatalf("unexpected authorization headers: %v", authHeaders)
	}
}

func TestOAuthClientDoReturnsErrorWhenForcedRefreshFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("token failure"))
		case "/resource":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("unauthorized"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := newOAuthClient(srv.URL+"/token", "id", "secret", "scope", true)
	client.httpClient = srv.Client()
	client.token = &TokenData{AccessToken: "old-token", RefreshToken: "r1"}
	client.expiresAt = time.Now().Add(time.Hour)

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/resource", nil)
	if err != nil {
		t.Fatalf("building request failed: %v", err)
	}

	resp, doErr := client.Do(req)
	if doErr == nil {
		if resp != nil {
			resp.Body.Close()
		}
		t.Fatal("expected error when forced refresh fails")
	}
	if resp != nil {
		resp.Body.Close()
		t.Fatal("expected nil response when forced refresh fails")
	}
}

func TestOAuthClientDoReturnsRetryUnauthorizedResponse(t *testing.T) {
	resourceHits := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":true,"data":{"access_token":"refreshed-token","token_type":"Bearer","expires_in":120,"refresh_token":"r2"}}`))
		case "/resource":
			resourceHits++
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("unauthorized"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := newOAuthClient(srv.URL+"/token", "id", "secret", "scope", true)
	client.httpClient = srv.Client()
	client.token = &TokenData{AccessToken: "old-token", RefreshToken: "r1"}
	client.expiresAt = time.Now().Add(time.Hour)

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/resource", nil)
	if err != nil {
		t.Fatalf("building request failed: %v", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Do returned error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected retry response status %d, got %d", http.StatusUnauthorized, resp.StatusCode)
	}
	if resourceHits != 2 {
		t.Fatalf("expected 2 resource calls (initial + retry), got %d", resourceHits)
	}
}

func TestOAuthClientDoReturnsErrorWhenRetryRequestFails(t *testing.T) {
	tokenCalls := 0
	resourceCalls := 0

	client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(req.URL.Path, "/token"):
			tokenCalls++
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"success":true,"data":{"access_token":"refreshed-token","token_type":"Bearer","expires_in":120,"refresh_token":"r2"}}`)),
				Header:     make(http.Header),
			}, nil
		default:
			resourceCalls++
			if resourceCalls == 1 {
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Body:       io.NopCloser(strings.NewReader("unauthorized")),
					Header:     make(http.Header),
				}, nil
			}
			return nil, errors.New("retry transport failure")
		}
	}))
	client.tokenURL = "https://example.test/token"
	client.token = &TokenData{AccessToken: "old-token", RefreshToken: "r1"}
	client.expiresAt = time.Now().Add(time.Hour)

	req, err := http.NewRequest(http.MethodGet, "https://example.test/resource", nil)
	if err != nil {
		t.Fatalf("building request failed: %v", err)
	}

	resp, doErr := client.Do(req)
	if doErr == nil {
		if resp != nil {
			resp.Body.Close()
		}
		t.Fatal("expected retry request error")
	}
	if resp != nil {
		resp.Body.Close()
		t.Fatal("expected nil response when retry request fails")
	}
	if tokenCalls == 0 {
		t.Fatal("expected forced refresh token call before retry")
	}
}

func TestRequestTokenBuildRequestFailure(t *testing.T) {
	client := newOAuthClient("://bad-url", "id", "secret", "scope", true)
	err := client.requestToken(context.Background(), url.Values{"grant_type": {"client_credentials"}})
	if err == nil {
		t.Fatal("expected error when request URL is invalid")
	}
}

func TestRecordGovAPIRequestStartInitializesStartedAt(t *testing.T) {
	client := newOAuthClient("https://example.test/token", "id", "secret", "scope", true)
	client.statsMu.Lock()
	client.statsStartedAt = time.Time{}
	client.statsTotalRequests = 0
	client.statsInFlight = 0
	client.statsPeakInFlight = 0
	client.statsMu.Unlock()

	client.recordGovAPIRequestStart()

	snapshot := client.snapshotGovAPIStats()
	if snapshot.StartedAt.IsZero() {
		t.Fatal("expected statsStartedAt to be initialized")
	}
	if snapshot.TotalRequests != 1 {
		t.Fatalf("expected total requests 1, got %d", snapshot.TotalRequests)
	}
	if snapshot.InFlight != 1 || snapshot.PeakInFlight != 1 {
		t.Fatalf("expected in-flight/peak both 1, got in_flight=%d peak=%d", snapshot.InFlight, snapshot.PeakInFlight)
	}
}

// The Fuel Finder API allows one concurrent request per client: concurrent
// callers (and the token request they trigger) must be serialised, and each
// body must still be readable after the slot is released.
func TestOAuthClientSendsOneRequestAtATime(t *testing.T) {
	var inFlight, maxInFlight atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			m := maxInFlight.Load()
			if n <= m || maxInFlight.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"success":true,"data":{"access_token":"tok","expires_in":3600}}`))
			return
		}
		_, _ = w.Write([]byte("page " + r.URL.Query().Get("n")))
	}))
	defer server.Close()

	client := newOAuthClient(server.URL+"/token", "id", "secret", "scope", true)

	const callers = 5
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/page?n=%d", server.URL, i), nil)
			resp, err := client.Do(req)
			if err != nil {
				errs <- err
				return
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				errs <- err
				return
			}
			if want := fmt.Sprintf("page %d", i); string(body) != want {
				errs <- fmt.Errorf("got body %q, want %q", body, want)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	if got := maxInFlight.Load(); got != 1 {
		t.Fatalf("expected at most 1 concurrent request at the server, got %d", got)
	}
	if peak := client.snapshotGovAPIStats().PeakInFlight; peak != 1 {
		t.Fatalf("expected peak in-flight stat of 1, got %d", peak)
	}
}

func TestOAuthClientSendGivesUpWaitingWhenContextCanceled(t *testing.T) {
	client := newOAuthClient("http://unused", "id", "secret", "scope", true)
	client.requestSlotOnce.Do(func() { client.requestSlot = make(chan struct{}, 1) })
	client.requestSlot <- struct{}{} // another request is in flight

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://unused/page", nil)
	if _, err := client.send(req); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestRequestTokenLifetime(t *testing.T) {
	tests := []struct {
		name         string
		expiresIn    string
		wantLifetime time.Duration
		wantWindow   time.Duration
	}{
		{"normal token renews 10m early", `,"expires_in":3600`, time.Hour, tokenEarlyRefreshWindow},
		{"short token renews halfway", `,"expires_in":120`, 2 * time.Minute, time.Minute},
		{"missing expires_in uses the default", ``, defaultTokenLifetime, tokenEarlyRefreshWindow},
		{"zero expires_in uses the default", `,"expires_in":0`, defaultTokenLifetime, tokenEarlyRefreshWindow},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"success":true,"data":{"access_token":"tok"` + tt.expiresIn + `}}`))
			}))
			defer srv.Close()

			client := newOAuthClient(srv.URL, "id", "secret", "scope", true)
			before := time.Now()
			if err := client.fetchToken(context.Background()); err != nil {
				t.Fatalf("fetchToken: %v", err)
			}
			if got := client.expiresAt.Sub(before); got < tt.wantLifetime || got > tt.wantLifetime+time.Second {
				t.Fatalf("expected lifetime about %v, got %v", tt.wantLifetime, got)
			}
			if client.refreshWindow != tt.wantWindow {
				t.Fatalf("expected refresh window %v, got %v", tt.wantWindow, client.refreshWindow)
			}
		})
	}
}

// A short-lived token is still valid for most of its life, so it must be
// reused rather than renewed before every request.
func TestShortLivedTokenIsReused(t *testing.T) {
	tokenRequests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenRequests++
		_, _ = w.Write([]byte(`{"success":true,"data":{"access_token":"tok","expires_in":300}}`))
	}))
	defer srv.Close()

	client := newOAuthClient(srv.URL, "id", "secret", "scope", true)
	for range 3 {
		if _, err := client.getValidToken(context.Background(), false); err != nil {
			t.Fatalf("getValidToken: %v", err)
		}
	}
	if tokenRequests != 1 {
		t.Fatalf("expected 1 token request for a 5 minute token, got %d", tokenRequests)
	}
}

func TestRejectedRefreshTokenIsDiscarded(t *testing.T) {
	grants := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		grants = append(grants, r.Form.Get("grant_type"))
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("invalid_grant"))
	}))
	defer srv.Close()

	client := newOAuthClient(srv.URL, "id", "secret", "scope", true)
	client.token = &TokenData{AccessToken: "old", RefreshToken: "r1"}
	client.expiresAt = time.Now().Add(-time.Minute)

	_, _ = client.getValidToken(context.Background(), false)
	_, _ = client.getValidToken(context.Background(), false)

	want := []string{"refresh_token", "client_credentials", "client_credentials"}
	if strings.Join(grants, ",") != strings.Join(want, ",") {
		t.Fatalf("expected grants %v (refresh token tried once, then discarded), got %v", want, grants)
	}
}

func TestOAuthClientDoDoesNotRefreshTokenOn403(t *testing.T) {
	tokenRequests, resourceHits := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			tokenRequests++
			_, _ = w.Write([]byte(`{"success":true,"data":{"access_token":"tok","expires_in":3600}}`))
			return
		}
		resourceHits++
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	client := newOAuthClient(srv.URL+"/token", "id", "secret", "scope", true)
	client.token = &TokenData{AccessToken: "tok"}
	client.expiresAt = time.Now().Add(time.Hour)

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/resource", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || resourceHits != 1 || tokenRequests != 0 {
		t.Fatalf("expected a single 403 with no token refresh, got status %d, %d resource hit(s), %d token request(s)", resp.StatusCode, resourceHits, tokenRequests)
	}
}

// A response bigger than maxGovAPIResponseBytes is refused rather than read
// into memory; one at the limit is fine.
func TestOAuthClientSendCapsResponseSize(t *testing.T) {
	for _, tt := range []struct {
		size    int
		wantErr bool
	}{
		{maxGovAPIResponseBytes, false},
		{maxGovAPIResponseBytes + 1, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(bytes.Repeat([]byte("x"), tt.size))
		}))
		client := newOAuthClient(srv.URL, "id", "secret", "scope", true)
		req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
		resp, err := client.send(req)
		srv.Close()

		if tt.wantErr {
			if err == nil || !strings.Contains(err.Error(), "over") {
				t.Fatalf("size %d: expected an over-size error, got %v", tt.size, err)
			}
			if stats := client.snapshotGovAPIStats(); stats.NetworkErrors != 1 || stats.InFlight != 0 {
				t.Fatalf("size %d: expected 1 failed request and none in flight, got %+v", tt.size, stats)
			}
			continue
		}
		if err != nil {
			t.Fatalf("size %d: unexpected error %v", tt.size, err)
		}
		body, _ := io.ReadAll(resp.Body)
		if len(body) != tt.size {
			t.Fatalf("size %d: got %d bytes", tt.size, len(body))
		}
	}
}

func TestBodyPreview(t *testing.T) {
	if got := bodyPreview([]byte("  short error \n")); got != "short error" {
		t.Fatalf("expected trimmed short body, got %q", got)
	}
	long := strings.Repeat("a", maxLoggedBodyBytes-1) + "é" + strings.Repeat("b", 100)
	got := bodyPreview([]byte(long))
	if !strings.HasSuffix(got, fmt.Sprintf("... (%d bytes)", len(long))) {
		t.Fatalf("expected a size suffix, got %q", got[len(got)-30:])
	}
	if !utf8.ValidString(got) {
		t.Fatal("expected the cut not to split a UTF-8 character")
	}
	if len(got) > maxLoggedBodyBytes+30 {
		t.Fatalf("expected the preview to be cut to about %d bytes, got %d", maxLoggedBodyBytes, len(got))
	}
}

func TestTokenRequestIsCanceledWithContext(t *testing.T) {
	started := make(chan struct{}, 1)
	client := newOAuthClient("https://example.test/token", "id", "secret", "scope", true)
	client.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		started <- struct{}{}
		<-req.Context().Done()
		return nil, req.Context().Err()
	})}

	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, 1)
	go func() {
		_, err := client.getValidToken(ctx, false)
		errs <- err
	}()

	<-started
	cancel()

	select {
	case err := <-errs:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("token request did not return after cancel")
	}
}

func TestRequestTokenRejectsMissingAccessToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"data":{"access_token":"","expires_in":3600}}`))
	}))
	defer srv.Close()

	client := newOAuthClient(srv.URL, "id", "secret", "scope", true)
	client.token = &TokenData{AccessToken: "previous"}

	if err := client.requestToken(context.Background(), url.Values{"grant_type": {"client_credentials"}}); err == nil {
		t.Fatal("expected an error for a token response without access_token")
	}
	if client.token.AccessToken != "previous" {
		t.Fatalf("expected the previous token to be kept, got %q", client.token.AccessToken)
	}
}

// A refresh response without refresh_token means the current one is still
// valid; it must not be dropped.
func TestRefreshResponseWithoutRefreshTokenKeepsCurrentOne(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"data":{"access_token":"new-access","expires_in":3600}}`))
	}))
	defer srv.Close()

	client := newOAuthClient(srv.URL, "id", "secret", "scope", true)
	client.token = &TokenData{AccessToken: "old-access", RefreshToken: "r1"}

	if err := client.refreshToken(context.Background()); err != nil {
		t.Fatalf("refreshToken: %v", err)
	}
	if client.token.AccessToken != "new-access" || client.token.RefreshToken != "r1" {
		t.Fatalf("expected new access token and kept refresh token r1, got %+v", client.token)
	}

	// A client credentials token has no refresh token to keep.
	if err := client.fetchToken(context.Background()); err != nil {
		t.Fatalf("fetchToken: %v", err)
	}
	if client.token.RefreshToken != "" {
		t.Fatalf("expected no refresh token after client credentials, got %q", client.token.RefreshToken)
	}
}
