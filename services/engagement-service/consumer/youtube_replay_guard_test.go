package consumer

import (
	"context"
	"testing"
	"time"

	"github.com/caesar/all-chat/services/engagement-service/models"
	"github.com/stretchr/testify/require"
)

func TestYouTubeReplayGuard_CommandAndOwnEchoAfterFiveMinutes(t *testing.T) {
	c, store, out := newCmdTest(t, true, models.ChatCommand{
		Kind: models.TriggerKeyword, Trigger: "سلام",
		Response: "سلام {user}، خوش آمدی!", CooldownSeconds: 0,
	})
	store.premium = true
	ctx := context.Background()
	original := job("UCchannel:live-one:renderer-one", "youtube", "سلام")
	original.StreamID = "live-one"
	c.handle(ctx, original)
	require.Len(t, out.sent, 1)
	reply := out.sent[0].text
	require.Greater(t, seenTTLFor("youtube"), 5*time.Minute)
	require.Equal(t, seenTTL, seenTTLFor("twitch"))
	require.Greater(t, c.rdb.TTL(ctx, youtubeEchoKey(ownerID, reply)).Val(), 5*time.Minute)
	require.NoError(t, c.rdb.Del(ctx, echoKey(ownerID, reply)).Err())
	c.handle(ctx, original)
	require.Len(t, out.sent, 1)
	ownReplay := job("UCchannel:live-one:bot-reply", "youtube", reply)
	ownReplay.StreamID = "live-one"
	c.handle(ctx, ownReplay)
	require.Len(t, out.sent, 1)
	fresh := job("UCchannel:live-one:renderer-two", "youtube", "سلام")
	fresh.StreamID = "live-one"
	c.handle(ctx, fresh)
	require.Len(t, out.sent, 2, "a new distinct greeting must still work")
}
