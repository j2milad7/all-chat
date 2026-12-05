package ytlive

import (
	"context"
	"errors"
	"testing"
)

func TestParseOGTitle(t *testing.T) {
	page := `<html><head><meta property="og:title" content="Live &amp; kicking &#39;now&#39;"><title>x</title>`
	if got := parseOGTitle(page); got != "Live & kicking 'now'" {
		t.Fatalf("got %q", got)
	}
	if got := parseOGTitle("<html></html>"); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestWithFallback(t *testing.T) {
	fail := func(context.Context, string) (string, error) { return "", errors.New("no") }
	ok := func(context.Context, string) (string, error) { return "From page", nil }
	if got, err := WithFallback(fail, ok)(context.Background(), "x"); err != nil || got != "From page" {
		t.Fatalf("got %q, %v", got, err)
	}
	first := func(context.Context, string) (string, error) { return "oEmbed", nil }
	if got, _ := WithFallback(first, ok)(context.Background(), "x"); got != "oEmbed" {
		t.Fatalf("got %q", got)
	}
}
