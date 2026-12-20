// Copyright 2026 Cheetah Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package rest drives the public Cheetah API and counts response body bytes.
package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
)

type Client struct {
	base, token string
	http        http.Client
}

func New(base, token string) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("benchmark server must be an HTTP(S) base URL without credentials, query or fragment")
	}
	return &Client{base: strings.TrimRight(base, "/"), token: token, http: http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// Stats is scoped to a serial API operation or run, not shared across runs.
type Stats struct {
	Calls int   `json:"api_calls"`
	Bytes int64 `json:"response_body_bytes"`
}

func (c *Client) request(ctx context.Context, stats *Stats, method, endpoint string, body []byte) ([]byte, error) {
	var input io.Reader
	if body != nil {
		input = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+endpoint, input)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept-Encoding", "identity")
	stats.Calls++
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		n, _ := io.Copy(io.Discard, resp.Body)
		stats.Bytes += n
		return nil, fmt.Errorf("%s %s: HTTP %d, expected 200", method, endpoint, resp.StatusCode)
	}
	data, err := io.ReadAll(resp.Body)
	stats.Bytes += int64(len(data))
	return data, err
}

func (c *Client) pipeline(ctx context.Context, stats *Stats, method, endpoint string, body []byte) (*model.Pipeline, error) {
	data, err := c.request(ctx, stats, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	var p model.Pipeline
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("decode %s %s: %w", method, endpoint, err)
	}
	if p.ID <= 0 || p.Number <= 0 {
		return nil, fmt.Errorf("%s %s returned no pipeline ID/number", method, endpoint)
	}
	return &p, nil
}

func (c *Client) Trigger(ctx context.Context, stats *Stats, repo int64, branch string, variables map[string]string) (*model.Pipeline, error) {
	body, err := json.Marshal(model.PipelineOptions{Branch: branch, Variables: variables})
	if err != nil {
		return nil, err
	}
	return c.pipeline(ctx, stats, http.MethodPost, fmt.Sprintf("/api/repos/%d/pipelines", repo), body)
}

func (c *Client) Wait(ctx context.Context, stats *Stats, repo, number int64, interval time.Duration) (*model.Pipeline, error) {
	endpoint := fmt.Sprintf("/api/repos/%d/pipelines/%d", repo, number)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
		p, err := c.pipeline(ctx, stats, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		switch p.Status {
		case model.StatusCreated, model.StatusPending, model.StatusRunning:
			timer.Reset(interval)
		case model.StatusSuccess, model.StatusFailure, model.StatusError, model.StatusKilled, model.StatusCanceled, model.StatusSkipped, model.StatusDeclined:
			return p, nil
		default:
			return nil, fmt.Errorf("pipeline %d reported unexpected state %q", number, p.Status)
		}
	}
}

func (c *Client) Logs(ctx context.Context, stats *Stats, repo, number, step int64) ([]byte, error) {
	return c.request(ctx, stats, http.MethodGet, fmt.Sprintf("/api/repos/%d/logs/%d/%d", repo, number, step), nil)
}
