package ytlive

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestGet_FetchesOnceInTheBackground(t *testing.T) {
	var calls atomic.Int32
	titles := New(func(_ context.Context, id string) (string, error) {
		calls.Add(1)
		return "  Ali   plays\nGTA  ", nil
	})
	if got := titles.Get("dQw4w9WgXcQ"); got != "" {
		t.Fatalf("first Get must not block, got %q", got)
	}
	waitFor(t, func() bool { return titles.Get("dQw4w9WgXcQ") != "" })
	if got := titles.Get("dQw4w9WgXcQ"); got != "Ali plays GTA" {
		t.Fatalf("got %q", got)
	}
	if calls.Load() != 1 {
		t.Fatalf("want one lookup, got %d", calls.Load())
	}
}

func TestGet_IgnoresBadIDsAndRetriesFailuresLater(t *testing.T) {
	var calls atomic.Int32
	titles := New(func(context.Context, string) (string, error) {
		calls.Add(1)
		return "", errors.New("private")
	})
	now := time.Now()
	titles.now = func() time.Time { return now }
	if titles.Get("bad id!") != "" || calls.Load() != 0 {
		t.Fatal("a bad id must not be looked up")
	}
	titles.Get("dQw4w9WgXcQ")
	waitFor(t, func() bool {
		titles.mu.Lock()
		defer titles.mu.Unlock()
		return !titles.byID["dQw4w9WgXcQ"].pending
	})
	titles.Get("dQw4w9WgXcQ")
	if calls.Load() != 1 {
		t.Fatalf("a failure waits before retrying, got %d calls", calls.Load())
	}
	now = now.Add(retryAfter + time.Second)
	titles.Get("dQw4w9WgXcQ")
	waitFor(t, func() bool { return calls.Load() == 2 })
}

func TestClean_TruncatesLongTitles(t *testing.T) {
	if got := clean(strings.Repeat("x", 300)); len([]rune(got)) != maxTitle {
		t.Fatalf("got %d runes", len([]rune(got)))
	}
}

func TestOEmbed_ReadsTheTitle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.RawQuery, "dQw4w9WgXcQ") {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"title":"Live 2"}`))
	}))
	defer srv.Close()
	client := srv.Client()
	client.Transport = rewrite{srv.URL, client.Transport}
	title, err := OEmbed(client)(context.Background(), "dQw4w9WgXcQ")
	if err != nil || title != "Live 2" {
		t.Fatalf("got %q, %v", title, err)
	}
}

// rewrite sends every request to the test server.
type rewrite struct {
	base string
	next http.RoundTripper
}

func (r rewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	u := *req.URL
	target, _ := http.NewRequest(req.Method, r.base+u.Path+"?"+u.RawQuery, nil)
	target = target.WithContext(req.Context())
	next := r.next
	if next == nil {
		next = http.DefaultTransport
	}
	return next.RoundTrip(target)
}
