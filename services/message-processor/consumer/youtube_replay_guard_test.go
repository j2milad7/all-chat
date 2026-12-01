package consumer

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/caesar/all-chat/services/message-processor/dedup"
	"github.com/caesar/all-chat/services/message-processor/models"
	"github.com/caesar/all-chat/services/message-processor/registry"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
)

func youtubeReplayRaw(t *testing.T, internalID, rendererID, videoID string) redis.XMessage {
	t.Helper()
	raw := &models.RawChatMessage{
		MessageID: internalID, Platform: "youtube", ChannelID: "UCchannel", StreamID: videoID,
		UserID: "viewer", Username: "viewer", Text: "سلام", Timestamp: time.Now().UTC(),
		Tags: map[string]string{"youtube_message_id": rendererID},
	}
	data, err := json.Marshal(raw)
	require.NoError(t, err)
	return redis.XMessage{ID: "0-1", Values: map[string]interface{}{"data": string(data)}}
}

func TestYouTubeReplayGuard_DropsSameRendererAfterSixMinutes(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	log := zaptest.NewLogger(t)
	calls := 0
	c := NewStreamConsumer(client, log, sharedTestMetrics,
		func(_ context.Context, _ *models.RawChatMessage) error { calls++; return nil },
		nil, registry.NewRedisDeletionBuffer(client, time.Hour), "test")
	c.SetNativeDeduplicator(dedup.NewDeduplicator(client, log))
	ctx := context.Background()
	require.NoError(t, c.processMessage(ctx, youtubeReplayRaw(t, "uuid-1", "yt-one", "live-one")))
	mr.FastForward(6 * time.Minute)
	require.NoError(t, c.processMessage(ctx, youtubeReplayRaw(t, "uuid-2", "yt-one", "live-one")))
	require.Equal(t, 1, calls, "a delayed replay must not be displayed again")
	require.NoError(t, c.processMessage(ctx, youtubeReplayRaw(t, "uuid-3", "yt-two", "live-one")))
	require.Equal(t, 2, calls, "a genuine new greeting must pass")
	require.NoError(t, c.processMessage(ctx, youtubeReplayRaw(t, "uuid-4", "yt-one", "live-two")))
	require.Equal(t, 3, calls, "different simultaneous streams stay isolated")
}

func TestYouTubeReplayGuard_UsesOriginalMessageIDForCommands(t *testing.T) {
	a := &models.RawChatMessage{
		MessageID: "new-random-1", Platform: "youtube", ChannelID: "UCchannel",
		StreamID: "live-one", Tags: map[string]string{"youtube_message_id": "renderer-one"},
	}
	b := &models.RawChatMessage{
		MessageID: "new-random-2", Platform: "youtube", ChannelID: "UCchannel",
		StreamID: "live-one", Tags: map[string]string{"youtube_message_id": "renderer-one"},
	}
	require.Equal(t, commandJob(a).MessageID, commandJob(b).MessageID)
	b.StreamID = "live-two"
	require.NotEqual(t, commandJob(a).MessageID, commandJob(b).MessageID)
	b.Tags = map[string]string{}
	require.Equal(t, b.MessageID, commandJob(b).MessageID)
}
