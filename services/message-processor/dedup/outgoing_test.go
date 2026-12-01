package dedup

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/caesar/all-chat/shared/sendall"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

func TestIsOutgoing_MatchesTextAllChatJustPosted(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	d := NewDeduplicator(client, zap.NewNop())
	ctx := context.Background()

	if err := client.Set(ctx, sendall.OutgoingKey("kick", "!discord join us"), "1", sendall.OutgoingTTL).Err(); err != nil {
		t.Fatal(err)
	}
	if !d.IsOutgoing(ctx, "kick", "  !Discord   join us ") {
		t.Error("the echo of a marked message must match after normalization")
	}
	if d.IsOutgoing(ctx, "twitch", "!discord join us") {
		t.Error("a mark is per platform")
	}
	if d.IsOutgoing(ctx, "kick", "something else") || d.IsOutgoing(ctx, "kick", "  ") {
		t.Error("other or empty text must not match")
	}
	server.FastForward(sendall.OutgoingTTL + 1)
	if d.IsOutgoing(ctx, "kick", "!discord join us") {
		t.Error("the mark expires")
	}
}
