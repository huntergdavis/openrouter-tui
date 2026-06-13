package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

const apiBase = "https://openrouter.ai/api/v1"

// Stats is a single read-only snapshot of account state pulled from OpenRouter.
// All money values are in USD credits. TotalUsage is cumulative (monotonic),
// which is what lets us derive per-period spend by diffing snapshots over time.
type Stats struct {
	Fetched      time.Time `json:"t"`
	TotalCredits float64   `json:"total_credits"` // lifetime credits purchased
	TotalUsage   float64   `json:"total_usage"`   // lifetime credits used (cumulative)
	HasCredits   bool      `json:"-"`             // whether /credits succeeded

	// Supplemental fields from /key (best-effort; may be zero/nil).
	Label          string   `json:"-"`
	KeyLimit       *float64 `json:"-"` // per-key spend limit, if one is set
	KeyLimitLeft   *float64 `json:"-"`
	KeyUsage       float64  `json:"-"`
	IsFreeTier     bool     `json:"-"`
	RateLimitReq   int      `json:"-"`
	RateLimitEvery string   `json:"-"`
}

// Remaining returns credits left on the account (purchased minus used).
func (s Stats) Remaining() float64 { return s.TotalCredits - s.TotalUsage }

// Client is a minimal read-only OpenRouter API client. It only ever issues
// GET requests — it cannot create, modify, or spend anything.
type Client struct {
	http      *http.Client
	apiKey    string // inference key, used for /key
	provKey   string // provisioning/management key, used for /credits (optional)
}

func NewClient(apiKey, provKey string) *Client {
	return &Client{
		http:    &http.Client{Timeout: 15 * time.Second},
		apiKey:  apiKey,
		provKey: provKey,
	}
}

func (c *Client) get(ctx context.Context, path, bearer string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s -> %s: %s", path, resp.Status, snippet(body))
	}
	return json.Unmarshal(body, out)
}

// Fetch pulls a fresh snapshot. It prefers /credits for the authoritative
// lifetime totals, and supplements with /key for label, limit and rate info.
// Whichever calls succeed contribute their fields; an error is only returned
// if nothing usable could be fetched.
func (c *Client) Fetch(ctx context.Context) (Stats, error) {
	var s Stats
	s.Fetched = time.Now()

	var credErr, keyErr error

	// /credits needs a provisioning key. Fall back to the inference key in
	// case the user only set one env var to a provisioning key.
	credKey := c.provKey
	if credKey == "" {
		credKey = c.apiKey
	}
	if credKey != "" {
		var cr struct {
			Data struct {
				TotalCredits float64 `json:"total_credits"`
				TotalUsage   float64 `json:"total_usage"`
			} `json:"data"`
		}
		if credErr = c.get(ctx, "/credits", credKey, &cr); credErr == nil {
			s.TotalCredits = cr.Data.TotalCredits
			s.TotalUsage = cr.Data.TotalUsage
			s.HasCredits = true
		}
	}

	if c.apiKey != "" {
		var kr struct {
			Data struct {
				Label          string   `json:"label"`
				Usage          float64  `json:"usage"`
				Limit          *float64 `json:"limit"`
				LimitRemaining *float64 `json:"limit_remaining"`
				IsFreeTier     bool     `json:"is_free_tier"`
				RateLimit      struct {
					Requests float64 `json:"requests"`
					Interval string  `json:"interval"`
				} `json:"rate_limit"`
			} `json:"data"`
		}
		if keyErr = c.get(ctx, "/key", c.apiKey, &kr); keyErr == nil {
			s.Label = kr.Data.Label
			s.KeyUsage = kr.Data.Usage
			s.KeyLimit = kr.Data.Limit
			s.KeyLimitLeft = kr.Data.LimitRemaining
			s.IsFreeTier = kr.Data.IsFreeTier
			s.RateLimitReq = int(kr.Data.RateLimit.Requests)
			s.RateLimitEvery = kr.Data.RateLimit.Interval
			// If /credits was unavailable, approximate lifetime usage from the
			// key's own cumulative usage so the time-series still works.
			if !s.HasCredits {
				s.TotalUsage = kr.Data.Usage
			}
		}
	}

	if credErr != nil && keyErr != nil {
		return s, fmt.Errorf("credits: %v; key: %v", credErr, keyErr)
	}
	if !s.HasCredits && keyErr != nil {
		return s, keyErr
	}
	return s, nil
}

func snippet(b []byte) string {
	const n = 200
	if len(b) > n {
		return string(b[:n]) + "…"
	}
	return string(b)
}
