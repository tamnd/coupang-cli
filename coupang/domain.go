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
	"errors"
	"fmt"
	"strings"

	"github.com/tamnd/any-cli/kit"
	"github.com/tamnd/any-cli/kit/errs"
)

func init() { kit.Register(Domain{}) }

// Domain is the Coupang driver for the kit framework.
type Domain struct{}

// Info describes the scheme and identity used by both the standalone binary
// and multi-domain hosts.
func (Domain) Info() kit.DomainInfo {
	return kit.DomainInfo{
		Scheme:  "coupang",
		Aliases: []string{"cp"},
		Hosts:   []string{Host, "www.coupang.com"},
		Identity: kit.Identity{
			Binary: "coupang",
			Short:  "Fetch public Coupang product data from the command line",
			Long: `coupang turns coupang.com into a fast, scriptable command line.

Search products, compare prices, and pipe results to jq or your spreadsheet.
No API key required: this CLI reads the same public pages your browser sees.

Note: Coupang uses Akamai anti-bot protection. Requests from datacenter IPs
typically receive a 403 (exit 5). A residential IP or --proxy helps.

Quick start:
  coupang search "laptop"
  coupang search "노트북" --limit 50
  coupang search "스마트폰" -o jsonl
  coupang search "TV" --sort price-asc`,
			Site: "coupang.com",
			Repo: "https://github.com/tamnd/coupang-cli",
		},
	}
}

// Register installs the client factory and operations onto app.
func (Domain) Register(app *kit.App) {
	app.SetClient(newClient)

	kit.Handle(app, kit.OpMeta{
		Name:    "search",
		Group:   "products",
		Summary: "Search Coupang products",
		Args:    []kit.Arg{{Name: "query", Help: "search query (Korean or English)"}},
	}, searchProducts)
}

func newClient(_ context.Context, cfg kit.Config) (any, error) {
	c := DefaultConfig()
	if cfg.UserAgent != "" {
		c.UserAgent = cfg.UserAgent
	}
	if cfg.Rate > 0 {
		c.Rate = cfg.Rate
	}
	if cfg.Retries > 0 {
		c.Retries = cfg.Retries
	}
	if cfg.Timeout > 0 {
		c.Timeout = cfg.Timeout
	}
	return NewClient(c), nil
}

type searchInput struct {
	Query  string  `kit:"arg"  help:"search query"`
	Limit  int     `kit:"flag" help:"max results (1-80)" default:"20"`
	Sort   string  `kit:"flag" help:"sort order: relevance|price-asc|price-desc|popularity|newest" default:"relevance"`
	Client *Client `kit:"inject"`
}

func searchProducts(ctx context.Context, in searchInput, emit func(Product) error) error {
	if strings.TrimSpace(in.Query) == "" {
		return errs.Usage("query is required")
	}
	products, err := in.Client.SearchCtx(ctx, in.Query, in.Limit, in.Sort)
	if err != nil {
		return mapErr(err)
	}
	for _, p := range products {
		if err := emit(p); err != nil {
			return err
		}
	}
	return nil
}

// Classify turns a coupang product URL or ID into (type, id).
func (Domain) Classify(input string) (uriType, id string, err error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", "", errs.Usage("empty input")
	}
	// https://www.coupang.com/vp/products/1234567890
	if idx := strings.Index(input, "/vp/products/"); idx >= 0 {
		parts := strings.Split(input[idx+len("/vp/products/"):], "?")
		if parts[0] != "" {
			return "product", parts[0], nil
		}
	}
	// bare numeric ID
	if isNumeric(input) {
		return "product", input, nil
	}
	return "", "", errs.Usage("coupang: unrecognized reference: %q", input)
}

// Locate returns the canonical coupang URL for a (type, id).
func (Domain) Locate(uriType, id string) (string, error) {
	switch uriType {
	case "product":
		return fmt.Sprintf("https://www.coupang.com/vp/products/%s", id), nil
	default:
		return "", errs.Usage("coupang has no resource type %q", uriType)
	}
}

func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrBlocked) {
		return errs.RateLimited("%s", err.Error())
	}
	if errors.Is(err, ErrNotFound) {
		return errs.NotFound("%s", err.Error())
	}
	return err
}

func isNumeric(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
