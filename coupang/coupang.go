// Copyright 2026 Duc-Tam Nguyen
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package coupang is the library behind the coupang command line:
// the HTTP client, HTML parsers, and typed data models for coupang.com.
//
// Coupang is South Korea's largest e-commerce platform. The search endpoint
// serves server-rendered HTML behind Akamai edge protection. Requests from
// datacenter IPs typically receive HTTP 403; the client maps this to
// ErrBlocked so callers can exit with code 5 rather than reporting an error.
package coupang

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Host is the primary hostname this client targets.
const Host = "coupang.com"

// DefaultUserAgent is the browser User-Agent sent on every request.
// A real browser UA is required; a bot-style UA is immediately blocked.
const DefaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

// ErrBlocked is returned when Coupang's anti-bot layer (Akamai) blocks the
// request. Callers should map this to exit code 5.
var ErrBlocked = errors.New("coupang: access blocked by anti-bot (Akamai); try a residential IP or --proxy")

// ErrNotFound is returned when a resource is not found (HTTP 404).
var ErrNotFound = errors.New("coupang: not found")

// Config holds constructor parameters for Client.
type Config struct {
	BaseURL   string
	UserAgent string
	Rate      time.Duration
	Retries   int
	Timeout   time.Duration
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		BaseURL:   "https://www.coupang.com",
		UserAgent: DefaultUserAgent,
		Rate:      1 * time.Second,
		Retries:   3,
		Timeout:   30 * time.Second,
	}
}

// Client is a rate-limited HTTP client for coupang.com.
type Client struct {
	cfg  Config
	http *http.Client
	mu   sync.Mutex
	last time.Time
}

// NewClient returns a Client configured with cfg.
func NewClient(cfg Config) *Client {
	transport := &http.Transport{
		MaxIdleConns:        16,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	return &Client{
		cfg:  cfg,
		http: &http.Client{Timeout: cfg.Timeout, Transport: transport},
	}
}

// Product is one search result from coupang.com.
type Product struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	Price       int64   `json:"price"`        // in KRW; 0 if unknown
	Currency    string  `json:"currency"`     // always "KRW"
	Rating      float64 `json:"rating"`       // 0.0 if no ratings
	ReviewCount int     `json:"review_count"` // 0 if no reviews
	URL         string  `json:"url"`
	Image       string  `json:"image"`
}

// SortMap maps user-friendly sort names to coupang rank parameters.
var SortMap = map[string]string{
	"relevance":     "scoreDesc",
	"price-asc":     "priceAsc",
	"price-desc":    "priceDesc",
	"popularity":    "saleCountDesc",
	"newest":        "newestDesc",
	"scoreDesc":     "scoreDesc",
	"priceAsc":      "priceAsc",
	"priceDesc":     "priceDesc",
	"saleCountDesc": "saleCountDesc",
	"newestDesc":    "newestDesc",
}

// SearchCtx fetches products matching query, up to limit items, sorted by sort.
func (c *Client) SearchCtx(ctx context.Context, query string, limit int, sort string) ([]Product, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 80 {
		limit = 80
	}

	rankParam := "scoreDesc"
	if v, ok := SortMap[sort]; ok {
		rankParam = v
	}

	u := fmt.Sprintf("%s/np/search?q=%s&limit=%d&rank=%s",
		c.cfg.BaseURL,
		url.QueryEscape(query),
		limit,
		rankParam,
	)

	body, err := c.get(ctx, u)
	if err != nil {
		return nil, err
	}

	if isBlocked(200, body) {
		return nil, ErrBlocked
	}

	return parseSearch(body, c.cfg.BaseURL), nil
}

// isBlocked returns true when the body contains bot-challenge signals.
func isBlocked(statusCode int, body []byte) bool {
	if statusCode == http.StatusForbidden {
		return true
	}
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "access denied") ||
		strings.Contains(lower, "captcha") ||
		strings.Contains(lower, "robot check") ||
		strings.Contains(lower, "bot check")
}

var (
	productBlockRE = regexp.MustCompile(`(?s)<li[^>]+class="[^"]*search-product[^"]*"[^>]+data-id="(\d+)"[^>]*>(.*?)</li>`)
	nameRE         = regexp.MustCompile(`(?i)class="name"[^>]*>\s*([^<]+)\s*<`)
	priceRE        = regexp.MustCompile(`(?i)class="price-value"[^>]*>([\d,]+)<`)
	ratingRE       = regexp.MustCompile(`(?i)class="rating"[^>]*>([\d.]+)<`)
	reviewCountRE  = regexp.MustCompile(`(?i)class="count"[^>]*>\(?(\d[\d,]*)\)?<`)
	productHrefRE  = regexp.MustCompile(`(?i)class="product-name"[^>]+href="([^"]+)"`)
	imgSrcRE       = regexp.MustCompile(`(?is)class="[^"]*thumbnail[^"]*"[^>]*>.*?<img[^>]+src="([^"]+)"`)
)

// parseSearch extracts products from Coupang search result HTML.
func parseSearch(body []byte, baseURL string) []Product {
	var products []Product
	for _, m := range productBlockRE.FindAllSubmatch(body, -1) {
		id := string(m[1])
		block := m[2]

		p := Product{
			ID:       id,
			Currency: "KRW",
		}

		if nm := nameRE.FindSubmatch(block); len(nm) > 1 {
			p.Title = cleanText(string(nm[1]))
		}
		if pm := priceRE.FindSubmatch(block); len(pm) > 1 {
			p.Price = parsePrice(string(pm[1]))
		}
		if rm := ratingRE.FindSubmatch(block); len(rm) > 1 {
			p.Rating, _ = strconv.ParseFloat(strings.TrimSpace(string(rm[1])), 64)
		}
		if rcm := reviewCountRE.FindSubmatch(block); len(rcm) > 1 {
			p.ReviewCount = parseCount(string(rcm[1]))
		}
		if hm := productHrefRE.FindSubmatch(block); len(hm) > 1 {
			p.URL = absURL(baseURL, string(hm[1]))
		}
		if im := imgSrcRE.FindSubmatch(block); len(im) > 1 {
			p.Image = string(im[1])
		}

		if p.URL == "" && id != "" {
			p.URL = baseURL + "/vp/products/" + id
		}

		products = append(products, p)
	}
	return products
}

func cleanText(s string) string {
	s = html.UnescapeString(s)
	s = strings.Map(func(r rune) rune {
		if r < 32 {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

func parsePrice(s string) int64 {
	s = strings.ReplaceAll(s, ",", "")
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}

func parseCount(s string) int {
	s = strings.ReplaceAll(s, ",", "")
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

func absURL(baseURL, href string) string {
	if strings.HasPrefix(href, "http") {
		return href
	}
	if strings.HasPrefix(href, "//") {
		return "https:" + href
	}
	return strings.TrimSuffix(baseURL, "/") + "/" + strings.TrimPrefix(href, "/")
}

// get fetches a URL with retry and pacing.
func (c *Client) get(ctx context.Context, rawURL string) ([]byte, error) {
	var lastErr error
	attempts := c.cfg.Retries
	if attempts < 1 {
		attempts = 1
	}
	for attempt := 1; attempt <= attempts; attempt++ {
		if attempt > 1 {
			wait := time.Duration(attempt-1) * 500 * time.Millisecond
			if wait > 10*time.Second {
				wait = 10 * time.Second
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}
		}

		c.pace()
		body, code, err := c.do(rawURL)
		if err != nil {
			lastErr = err
			continue
		}
		if code == http.StatusForbidden {
			return body, ErrBlocked
		}
		if code == http.StatusNotFound {
			return body, ErrNotFound
		}
		if code == http.StatusTooManyRequests || code >= 500 {
			lastErr = fmt.Errorf("http %d", code)
			continue
		}
		if code != http.StatusOK {
			return nil, fmt.Errorf("http %d", code)
		}
		return body, nil
	}
	return nil, fmt.Errorf("get %s after %d attempts: %w", rawURL, attempts, lastErr)
}

func (c *Client) do(rawURL string) ([]byte, int, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", c.cfg.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "ko-KR,ko;q=0.9,en-US;q=0.8,en;q=0.7")
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	var reader io.Reader = resp.Body
	if resp.Header.Get("Content-Encoding") == "gzip" {
		gr, gerr := gzip.NewReader(resp.Body)
		if gerr == nil {
			defer func() { _ = gr.Close() }()
			reader = gr
		}
	}

	body, err := io.ReadAll(io.LimitReader(reader, 16<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

func (c *Client) pace() {
	if c.cfg.Rate <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if wait := c.cfg.Rate - time.Since(c.last); wait > 0 {
		time.Sleep(wait)
	}
	c.last = time.Now()
}
