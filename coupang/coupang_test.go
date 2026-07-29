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

package coupang

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

const searchFixture = `<!DOCTYPE html>
<html>
<body>
<ul id="productList">
  <li class="search-product" data-id="1234567890">
    <div class="search-product-wrap">
      <div class="thumbnail"><img src="https://img.coupangcdn.com/thumb.jpg" alt="Test Laptop"></div>
      <div class="descriptions">
        <a href="/vp/products/1234567890?q=laptop" class="product-name">
          <div class="name">Test Laptop Pro 15</div>
        </a>
        <div class="product-price-area">
          <strong class="price-value">1,290,000</strong><span class="unit">원</span>
        </div>
        <div class="rating-star">
          <span class="rating">4.5</span>
          <span class="count">(2,847)</span>
        </div>
      </div>
    </div>
  </li>
</ul>
</body>
</html>`

const blockedFixture = `<!DOCTYPE html>
<html>
<body>
<H1>Access Denied</H1>
You don't have permission to access "http://www.coupang.com/np/search" on this server.
Reference #18.940aab71.1781581430.8a8a4609
</body>
</html>`

func TestSearch_ParsesProducts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(searchFixture))
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	cfg.Rate = 0

	c := NewClient(cfg)
	products, err := c.SearchCtx(context.Background(), "laptop", 10, "relevance")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(products) != 1 {
		t.Fatalf("want 1 product, got %d", len(products))
	}

	p := products[0]
	if p.ID != "1234567890" {
		t.Errorf("ID: want 1234567890, got %q", p.ID)
	}
	if p.Title != "Test Laptop Pro 15" {
		t.Errorf("Title: want %q, got %q", "Test Laptop Pro 15", p.Title)
	}
	if p.Price != 1290000 {
		t.Errorf("Price: want 1290000, got %d", p.Price)
	}
	if p.Currency != "KRW" {
		t.Errorf("Currency: want KRW, got %q", p.Currency)
	}
	if p.Rating != 4.5 {
		t.Errorf("Rating: want 4.5, got %f", p.Rating)
	}
	if p.ReviewCount != 2847 {
		t.Errorf("ReviewCount: want 2847, got %d", p.ReviewCount)
	}
	if p.Image != "https://img.coupangcdn.com/thumb.jpg" {
		t.Errorf("Image: want %q, got %q", "https://img.coupangcdn.com/thumb.jpg", p.Image)
	}
}

func TestSearch_BlockedResponse_403(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(blockedFixture))
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	cfg.Rate = 0
	cfg.Retries = 1

	c := NewClient(cfg)
	_, err := c.SearchCtx(context.Background(), "laptop", 10, "relevance")
	if err == nil {
		t.Fatal("expected error for 403 response, got nil")
	}
	if err != ErrBlocked {
		t.Errorf("want ErrBlocked, got %v", err)
	}
}

func TestSearch_BlockedResponse_200WithChallenge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<html><body>Access Denied - bot check required</body></html>`))
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	cfg.Rate = 0

	c := NewClient(cfg)
	_, err := c.SearchCtx(context.Background(), "laptop", 10, "relevance")
	if err != ErrBlocked {
		t.Errorf("want ErrBlocked for challenge page, got %v", err)
	}
}

func TestSearch_EmptyResults(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<html><body><ul id="productList"></ul></body></html>`))
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	cfg.Rate = 0

	c := NewClient(cfg)
	products, err := c.SearchCtx(context.Background(), "zzznoresults", 10, "relevance")
	if err != nil {
		t.Fatalf("unexpected error for empty results: %v", err)
	}
	if len(products) != 0 {
		t.Errorf("want 0 products, got %d", len(products))
	}
}

func TestSearch_RetriesOn429(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts < 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(searchFixture))
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	cfg.Rate = 0
	cfg.Retries = 3

	c := NewClient(cfg)
	products, err := c.SearchCtx(context.Background(), "laptop", 10, "relevance")
	if err != nil {
		t.Fatalf("unexpected error after retry: %v", err)
	}
	if len(products) == 0 {
		t.Error("expected products after retry, got none")
	}
	if attempts < 2 {
		t.Errorf("expected at least 2 attempts, got %d", attempts)
	}
}

func TestParseSearch_MultipleProducts(t *testing.T) {
	body := `<ul id="productList">
  <li class="search-product" data-id="111">
    <div class="name">Product A</div>
    <strong class="price-value">100,000</strong>
    <a href="/vp/products/111" class="product-name"></a>
  </li>
  <li class="search-product" data-id="222">
    <div class="name">Product B</div>
    <strong class="price-value">200,000</strong>
    <a href="/vp/products/222" class="product-name"></a>
  </li>
</ul>`
	products := parseSearch([]byte(body), "https://www.coupang.com")
	if len(products) != 2 {
		t.Fatalf("want 2 products, got %d", len(products))
	}
	if products[0].ID != "111" {
		t.Errorf("first product ID: want 111, got %q", products[0].ID)
	}
	if products[1].ID != "222" {
		t.Errorf("second product ID: want 222, got %q", products[1].ID)
	}
}

func TestSortMap(t *testing.T) {
	cases := map[string]string{
		"relevance":  "scoreDesc",
		"price-asc":  "priceAsc",
		"price-desc": "priceDesc",
		"popularity": "saleCountDesc",
		"newest":     "newestDesc",
	}
	for k, want := range cases {
		got, ok := SortMap[k]
		if !ok {
			t.Errorf("SortMap missing key %q", k)
			continue
		}
		if got != want {
			t.Errorf("SortMap[%q] = %q, want %q", k, got, want)
		}
	}
}
