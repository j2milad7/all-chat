package consumer

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/caesar/all-chat/services/engagement-service/models"
	"github.com/caesar/all-chat/services/engagement-service/repository"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type liveTestTimerStore struct {
	*fakeTimerStore
	channels []repository.TimerLiveChannel
}
func (f *liveTestTimerStore) TimerLiveChannels(_ context.Context, _ uuid.UUID) ([]repository.TimerLiveChannel, error) {
	return f.channels, nil
}

func TestLiveOnlyTimer_DoesNotClaimOrPostOffline(t *testing.T) {
	t.Setenv("CHAT_TIMER_LIVE_ONLY", "true")
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	ctx := context.Background()
	due := timer(new(20), nil, 25, 0, 0)
	due.ID, due.UserID, due.Message = uuid.New(), ownerID, "donation"
	store := &liveTestTimerStore{fakeTimerStore: &fakeTimerStore{timers: []models.EnabledChatTimer{{Timer: due, Premium: true}}},
		channels: []repository.TimerLiveChannel{{Platform: "twitch", ChannelID: "MYAMSquad"}, {Platform: "kick", ChannelID: "myamsquad"}, {Platform: "youtube", ChannelID: "UC123"}}}
	out := &fakeTimerOutput{}
	scheduler := NewTimerScheduler(rdb, store, out, &fakeEcho{}, zap.NewNop(), time.Second)

	scheduler.fireDue(ctx)
	require.Empty(t, out.sent)
	require.Empty(t, store.claims, "offline ticks must not advance last_fired_at")

	// Merely having the Twitch chat Source configured or its chat socket LIVE
	// is not evidence of an actual Twitch broadcast.
	require.NoError(t, rdb.HSet(ctx, "j2:chat:active:twitch:myamsquad", "id", "stale-live").Err())
	require.NoError(t, rdb.Expire(ctx, "j2:chat:active:twitch:myamsquad", 40*time.Hour).Err())
	scheduler.fireDue(ctx)
	require.Empty(t, out.sent, "stale Twitch live key must not trigger a timer")

	require.NoError(t, rdb.Set(ctx, "j2:chat:active:kick:myamsquad", "real-broadcast", 90*time.Second).Err())
	scheduler.fireDue(ctx)
	require.Len(t, out.sent, 1)
	require.Equal(t, "kick", out.sent[0].platform)
	require.Len(t, store.claims, 1)
	scheduler.fireDue(ctx)
	require.Len(t, out.sent, 1, "a claimed timer never posts twice")
}

func TestLiveOnlyTimer_OnlySendsToVerifiedLivePlatforms(t *testing.T) {
	t.Setenv("CHAT_TIMER_LIVE_ONLY", "true")
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	ctx := context.Background()
	store := &liveTestTimerStore{fakeTimerStore: &fakeTimerStore{},
		channels: []repository.TimerLiveChannel{{Platform: "twitch", ChannelID: "myamsquad"}, {Platform: "kick", ChannelID: "myamsquad"}, {Platform: "youtube", ChannelID: "UC123"}}}
	s := NewTimerScheduler(rdb, store, &fakeTimerOutput{}, nil, zap.NewNop(), time.Second)
	require.NoError(t, rdb.HSet(ctx, "j2:chat:active:twitch:myamsquad", "id", "tw-1").Err())
	require.NoError(t, rdb.Expire(ctx, "j2:chat:active:twitch:myamsquad", 48*time.Hour).Err())
	require.NoError(t, rdb.Set(ctx, "youtube:stream:active:UC123:video-1", "live", 90*time.Second).Err())
	require.NoError(t, rdb.Set(ctx, "youtube:stream:active:UC123:video-2", "live", 90*time.Second).Err())
	live, err := s.liveTimerPlatforms(ctx, ownerID)
	require.NoError(t, err)
	require.True(t, live["twitch"])
	require.True(t, live["youtube"])
	require.False(t, live["kick"])
}
