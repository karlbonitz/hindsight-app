package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Client talks to the Hindsight server.
type Client struct {
	base string
	http *http.Client
	ua   string

	// Sent is called with the exact body of every upload the server accepted (the app window shows
	// the last one, so players can see what left their computer).
	Sent func(body []byte)
}

var ErrRateLimited = errors.New("server is rate limiting uploads, will retry later")

// ForbiddenError: the server won't take uploads for this install (registered to another uploader, or blocked).
type ForbiddenError struct{ Message string }

func (e *ForbiddenError) Error() string { return "server refused this install: " + e.Message }

type RejectedError struct{ Message string }

func (e *RejectedError) Error() string { return "server rejected the upload: " + e.Message }

func NewClient(base string) *Client {
	return &Client{
		base: strings.TrimRight(base, "/"),
		http: &http.Client{Timeout: 60 * time.Second},
		ua:   fmt.Sprintf("HindsightUploader/%s (%s)", version, runtime.GOOS),
	}
}

type UploadResult struct {
	Accepted   int    `json:"accepted"`
	Duplicates int    `json:"duplicates"`
	Rejected   int    `json:"rejected"`
	Token      string `json:"token,omitempty"` // handed out once, when this uploader claims the install
}

// RelayGroup is one other player's records, carried by this computer.
type RelayGroup struct {
	Install string `json:"install"`
	Records []any  `json:"records"`
}

// Upload sends records as install. token proves the install is ours; "" asks the server for one.
// key is the addon's key ("" for addons older than 0.5), shown so the server can tie it to the install;
// gen goes with it, so the server knows the current private stats link (see StatsLink).
func (c *Client) Upload(ctx context.Context, install, token, key string, gen int, addon string, records []any, relayed []RelayGroup) (UploadResult, error) {
	var res UploadResult
	if records == nil {
		records = []any{}
	}
	payload := map[string]any{"install": install, "addon": addon, "records": records}
	if len(relayed) > 0 {
		payload["relayed"] = relayed
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return res, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/upload", bytes.NewReader(body))
	if err != nil {
		return res, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", c.ua)
	if token == "" {
		token = "new"
	}
	req.Header.Set("X-Hindsight-Token", token)
	if key != "" {
		req.Header.Set("X-Hindsight-Key", key)
		req.Header.Set("X-Hindsight-Stats-Gen", strconv.Itoa(gen))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return res, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return res, ErrRateLimited
	case resp.StatusCode == http.StatusForbidden:
		var e struct{ Error string }
		_ = json.Unmarshal(data, &e)
		return res, &ForbiddenError{Message: e.Error}
	case resp.StatusCode == http.StatusBadRequest:
		var e struct{ Error string }
		_ = json.Unmarshal(data, &e)
		return res, &RejectedError{Message: e.Error}
	case resp.StatusCode != http.StatusOK:
		return res, fmt.Errorf("upload failed: HTTP %d", resp.StatusCode)
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return res, fmt.Errorf("upload: unreadable answer: %w", err)
	}
	if c.Sent != nil {
		c.Sent(body)
	}
	return res, nil
}

type CrowdFile struct {
	Body        []byte
	ETag        string
	Build       int
	NotModified bool
	NotBuilt    bool
}

// Crowd downloads the latest crowd data unless it matches etag.
func (c *Client) Crowd(ctx context.Context, etag string) (CrowdFile, error) {
	var out CrowdFile
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/v1/crowd.lua", nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("User-Agent", c.ua)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotModified:
		out.NotModified = true
		return out, nil
	case http.StatusNotFound:
		out.NotBuilt = true
		return out, nil
	case http.StatusOK:
	default:
		return out, fmt.Errorf("crowd data download failed: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return out, err
	}
	// Only ever write a real crowd file into the addon folder.
	if !bytes.HasPrefix(body, []byte("-- Crowd data")) || !bytes.Contains(body, []byte("ns.Crowd = {")) {
		return out, errors.New("crowd data download doesn't look like a Hindsight crowd file")
	}
	out.Body = body
	out.ETag = resp.Header.Get("ETag")
	out.Build, _ = strconv.Atoi(resp.Header.Get("X-Hindsight-Build"))
	return out, nil
}

// Release gives up this uploader's claim on install (uninstalling), so a reinstall can claim it
// again. An install the server doesn't know needs nothing released.
func (c *Client) Release(ctx context.Context, install, token string) error {
	body, _ := json.Marshal(map[string]string{"install": install})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/installs/release", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("X-Hindsight-Token", token)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	var e struct{ Error string }
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&e)
	// The server never heard of the install: nothing to release. (A server too old to know this
	// request also answers 404, but differently: that one is an error.)
	if resp.StatusCode == http.StatusNotFound && e.Error == "no such install" {
		return nil
	}
	if e.Error == "" || resp.StatusCode == http.StatusNotFound {
		e.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return errors.New(e.Error)
}
