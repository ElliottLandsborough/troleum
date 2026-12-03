// HTTP server setup: routes, static files, caching and security headers.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path"
	"strings"
	"time"
)

// rootHandler serves index.html at / and the 404 page for any other path
// no other route matches.
func rootHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		serveNotFoundPage(w, r)
		return
	}
	// The page names the current main.css/main.js versions, so browsers and
	// the CDN must check it on every load (a cheap 304 when unchanged) rather
	// than keep a copy that points at old assets.
	w.Header().Set("Cache-Control", cacheControlRevalidate)
	http.ServeFile(w, r, "static/index.html")
}

func serveNotFoundPage(w http.ResponseWriter, r *http.Request) {
	content, err := os.ReadFile("static/404.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write(content)
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// Cache-Control values for the pages and files the site serves.
const (
	// A versioned asset (main.js?v=<build>) never changes at that URL: a new
	// build links a new ?v=, so it can be kept for a year without checking.
	cacheControlVersioned = "public, max-age=31536000, immutable"
	// Files whose URL stays the same across builds (favicons, preview image,
	// sitemap): kept for a day, so a changed file reaches everyone by then.
	cacheControlUnversioned = "public, max-age=86400"
	// The HTML page: may be stored, but must be checked on every use.
	cacheControlRevalidate = "no-cache"
)

// cacheAssets sets the caching headers for a static file: a year for a
// versioned URL (?v=, stamped into index.html at build time), a day
// otherwise.
func cacheAssets(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("v") != "" {
			w.Header().Set("Cache-Control", cacheControlVersioned)
		} else {
			w.Header().Set("Cache-Control", cacheControlUnversioned)
		}

		ext := strings.ToLower(path.Ext(r.URL.Path))

		// Explicit MIME types avoid platform-dependent fallbacks like text/plain.
		switch ext {
		case ".css":
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
		case ".js":
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		case ".png":
			w.Header().Set("Content-Type", "image/png")
		}

		next.ServeHTTP(w, r)
	})
}

func serveCachedFile(filePath string) http.Handler {
	return cacheAssets(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filePath)
	}))
}

// contentSecurityPolicy follows Google's allowlist policy for the Maps
// JavaScript API (developers.google.com/maps/documentation/javascript/content-security-policy),
// without 'unsafe-inline' scripts: the pages have no inline scripts or event
// handlers (the JSON-LD block is data and is not executed).
var contentSecurityPolicy = strings.Join([]string{
	"default-src 'self'",
	"script-src 'self' 'unsafe-eval' https://*.googleapis.com https://*.gstatic.com *.google.com https://*.ggpht.com *.googleusercontent.com blob:",
	"img-src 'self' https://*.googleapis.com https://*.gstatic.com *.google.com *.googleusercontent.com data:",
	"connect-src 'self' https://*.googleapis.com *.google.com https://*.gstatic.com data: blob:",
	"frame-src *.google.com",
	"font-src 'self' https://fonts.gstatic.com",
	"style-src 'self' 'unsafe-inline' https://fonts.googleapis.com",
	"worker-src blob:",
	"object-src 'none'",
	"base-uri 'self'",
	"form-action 'self'",
	"frame-ancestors 'none'",
}, "; ")

// contentSecurityPolicyHeader is Report-Only for now: browsers log
// violations to the console without blocking anything. Once the live site
// shows no violations, switch it to "Content-Security-Policy" to enforce.
const contentSecurityPolicyHeader = "Content-Security-Policy-Report-Only"

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Permissions-Policy", "geolocation=(self)")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set(contentSecurityPolicyHeader, contentSecurityPolicy)
		next.ServeHTTP(w, r)
	})
}

// requestScheme is the scheme the client used: the first X-Forwarded-Proto
// value from the proxy if it is http or https (anything else is ignored, as
// it ends up in a redirect URL), otherwise https if the request came over TLS.
func requestScheme(r *http.Request) string {
	forwardedProto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	switch proto := strings.ToLower(strings.TrimSpace(forwardedProto)); proto {
	case "http", "https":
		return proto
	}

	if r.TLS != nil {
		return "https"
	}

	return "http"
}

func canonicalizeHost(host string) string {
	hostname := host
	port := ""

	parsedHost, parsedPort, err := net.SplitHostPort(host)
	if err == nil {
		hostname = parsedHost
		port = parsedPort
	}

	trimmedHostname := strings.TrimSuffix(hostname, ".")
	if trimmedHostname == hostname {
		return host
	}

	if port == "" {
		return trimmedHostname
	}

	return net.JoinHostPort(trimmedHostname, port)
}

func canonicalHostRedirect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		canonicalHost := canonicalizeHost(r.Host)
		if canonicalHost == r.Host {
			next.ServeHTTP(w, r)
			return
		}

		target := requestScheme(r) + "://" + canonicalHost + r.URL.RequestURI()
		http.Redirect(w, r, target, http.StatusPermanentRedirect)
	})
}

// webServerAddr is the address the web server listens on. Swappable in tests.
var webServerAddr = "0.0.0.0:8080"

func setupWebServer() *http.Server {
	mux := http.NewServeMux()

	// ----------------------
	// API routes (no caching)
	// ----------------------

	// Get stations from memory.
	// Supported query params:
	// ?lat=...&lng=... sorts stations by distance to that location.
	// ?bbox=minLat,minLng,maxLat,maxLng filters stations to a bounding box.
	// ?fuel_type=E10 applies an exact fuel-type filter.
	mux.Handle("/api/stations", noStore(http.HandlerFunc(stationsAPIHandler)))

	// Get the current cached fuel type list.
	mux.Handle("/api/fuel-types", noStore(http.HandlerFunc(fuelTypesAPIHandler)))

	// Get operational stats about cache freshness, memory state, and Gov API usage.
	mux.Handle("/api/stats", noStore(http.HandlerFunc(statsAPIHandler)))

	// ----------------------
	// Root (index.html)
	// ----------------------
	mux.HandleFunc("/", rootHandler)

	// /main.css and /main.js are the new paths for the built assets, so we can serve them directly from the static directory with caching
	mux.Handle("/main.css", serveCachedFile("static/main.css"))
	mux.Handle("/main.js", serveCachedFile("static/main.js"))

	// /preview.png is the new path for the social media preview image, so we can serve it directly from the static directory with caching
	mux.Handle("/preview.png", serveCachedFile("static/preview.png"))
	mux.Handle("/sitemap.xml", serveCachedFile("static/sitemap.xml"))

	// Serve favicon and touch icon assets individually.
	mux.Handle("/favicon.ico", serveCachedFile("assets/favicon.ico"))
	mux.Handle("/assets/favicon-16x16.png", serveCachedFile("assets/favicon-16x16.png"))
	mux.Handle("/assets/favicon-32x32.png", serveCachedFile("assets/favicon-32x32.png"))
	mux.Handle("/assets/favicon-48x48.png", serveCachedFile("assets/favicon-48x48.png"))
	mux.Handle("/assets/apple-touch-icon-180x180.png", serveCachedFile("assets/apple-touch-icon-180x180.png"))
	mux.Handle("/assets/apple-touch-icon.png", serveCachedFile("assets/apple-touch-icon.png"))
	mux.Handle("/assets/android-chrome-192x192.png", serveCachedFile("assets/android-chrome-192x192.png"))
	mux.Handle("/assets/android-chrome-512x512.png", serveCachedFile("assets/android-chrome-512x512.png"))

	return &http.Server{
		Addr:           webServerAddr,
		Handler:        securityHeaders(canonicalHostRedirect(mux)),
		MaxHeaderBytes: 1 << 20,          // 1MB max for request headers (URL + all headers combined)
		ReadTimeout:    15 * time.Second, // Prevent slowloris attacks
		WriteTimeout:   15 * time.Second, // Prevent slow client writes
		IdleTimeout:    60 * time.Second, // Close idle connections
	}
}

// startWebServer starts listening and serving, and shuts the server down
// when ctx is canceled. It listens before returning, so an error such as the
// port already being in use is returned to the caller instead of leaving the
// process running without a web server.
func startWebServer(ctx context.Context) (*http.Server, error) {
	server := setupWebServer()

	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return nil, fmt.Errorf("web server could not listen on %s: %w", server.Addr, err)
	}
	log.Printf("[WEB] Starting web server on %s", listener.Addr())

	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("[WEB] Web server error: %v", err)
		}
	}()

	// Wait for context cancellation
	go func() {
		<-ctx.Done()
		log.Println("[WEB] Shutting down web server gracefully...")

		// Create shutdown context with 30 second timeout
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		if err := server.Shutdown(shutdownCtx); err != nil {
			log.Printf("[WEB] Web server shutdown error: %v", err)
		} else {
			log.Println("[WEB] Web server stopped gracefully")
		}
	}()

	return server, nil
}

// writeJSON writes data as a compact JSON response.
func writeJSON(w http.ResponseWriter, data any) error {
	w.Header().Set("Content-Type", "application/json")

	jsonData, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = w.Write(jsonData)
	return err
}
