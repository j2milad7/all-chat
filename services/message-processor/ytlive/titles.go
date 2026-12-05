// This file is part of All-Chat.
// Copyright (C) 2026 caesarakalaeii
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program. If not, see <https://www.gnu.org/licenses/>.

// Package ytlive names the YouTube live a chat message came from (J2Stream
// fork). A channel can run several lives at once, and the monitor view shows
// each YouTube message's live title so the streamer can tell them apart.
//
// Titles come from YouTube's public oEmbed endpoint (public and unlisted
// videos), fetched once per video in the background: Get never blocks, so the
// first messages of a new live may go out before its title is known.
package ytlive

import (
	"context"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	// retryAfter is how long a failed lookup waits before it is tried again.
	retryAfter = 10 * time.Minute
	// maxEntries bounds the cache; it is cleared when full (lives are few).
	maxEntries = 1000
	maxTitle   = 120
)

var videoID = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

// Fetcher returns a video's title.
type Fetcher func(ctx context.Context, videoID string) (string, error)

type entry struct {
	title   string
	pending bool
	retryAt time.Time
}

// Titles caches live titles by video ID.
type Titles struct {
	fetch Fetcher
	now   func() time.Time
	mu    sync.Mutex
	byID  map[string]*entry
}

// New returns a cache that looks titles up with fetch (oEmbed, then the watch
// page, when nil).
func New(fetch Fetcher) *Titles {
	if fetch == nil {
		client := &http.Client{Timeout: 5 * time.Second}
		fetch = WithFallback(OEmbed(client), WatchPage(client))
	}
	return &Titles{fetch: fetch, now: time.Now, byID: map[string]*entry{}}
}

// Get returns the title of videoID if it is known, and otherwise starts one
// background lookup and returns "".
func (t *Titles) Get(id string) string {
	if t == nil || !videoID.MatchString(id) {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.byID[id]
	if e != nil && (e.title != "" || e.pending || t.now().Before(e.retryAt)) {
		return e.title
	}
	if len(t.byID) >= maxEntries {
		t.byID = map[string]*entry{}
	}
	e = &entry{pending: true}
	t.byID[id] = e
	go t.lookup(id, e)
	return ""
}

func (t *Titles) lookup(id string, e *entry) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	title, err := t.fetch(ctx, id)
	title = clean(title)
	t.mu.Lock()
	defer t.mu.Unlock()
	e.pending = false
	if err != nil || title == "" {
		e.retryAt = t.now().Add(retryAfter)
		return
	}
	e.title = title
}

func clean(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxTitle {
		s = string(r[:maxTitle-1]) + "…"
	}
	return s
}

// OEmbed looks a title up on YouTube's oEmbed endpoint.
func OEmbed(client *http.Client) Fetcher {
	return func(ctx context.Context, id string) (string, error) {
		u := "https://www.youtube.com/oembed?format=json&url=" +
			url.QueryEscape("https://www.youtube.com/watch?v="+id)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return "", err
		}
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return "", &statusError{resp.StatusCode}
		}
		var body struct {
			Title string `json:"title"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 64<<10)).Decode(&body); err != nil {
			return "", err
		}
		return body.Title, nil
	}
}

type statusError struct{ code int }

func (e *statusError) Error() string { return "oembed: HTTP " + http.StatusText(e.code) }

// WithFallback tries primary and, when it fails or returns nothing, secondary.
func WithFallback(primary, secondary Fetcher) Fetcher {
	return func(ctx context.Context, id string) (string, error) {
		if title, err := primary(ctx, id); err == nil && strings.TrimSpace(title) != "" {
			return title, nil
		}
		return secondary(ctx, id)
	}
}

var ogTitle = regexp.MustCompile(`<meta\s+property="og:title"\s+content="([^"]*)"`)

// WatchPage reads the title from the video's watch page (og:title). oEmbed is
// refused for videos whose owner disabled embedding, but the watch page still
// names them.
func WatchPage(client *http.Client) Fetcher {
	return func(ctx context.Context, id string) (string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			"https://www.youtube.com/watch?v="+url.QueryEscape(id), nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("Accept-Language", "en")
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return "", &statusError{resp.StatusCode}
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return "", err
		}
		return parseOGTitle(string(body)), nil
	}
}

func parseOGTitle(page string) string {
	m := ogTitle.FindStringSubmatch(page)
	if m == nil {
		return ""
	}
	return html.UnescapeString(m[1])
}
