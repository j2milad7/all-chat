package consumer

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/caesar/all-chat/services/engagement-service/repository"
	"github.com/google/uuid"
)

// Only explicit, recently verified broadcasts can receive periodic timer posts.
// Redis keys represent verified *broadcasts*, not an overlay WebSocket or chatroom.
func timerLiveOnlyEnabled() bool {
	return strings.EqualFold(os.Getenv("CHAT_TIMER_LIVE_ONLY"), "true")
}

type timerLiveSourceStore interface {
	TimerLiveChannels(context.Context, uuid.UUID) ([]repository.TimerLiveChannel, error)
}

func (s *TimerScheduler) liveTimerPlatforms(ctx context.Context, owner uuid.UUID) (map[string]bool, error) {
	store, ok := s.store.(timerLiveSourceStore)
	if !ok {
		return nil, errors.New("timer source lookup unavailable")
	}
	channels, err := store.TimerLiveChannels(ctx, owner)
	if err != nil {
		return nil, err
	}
	live := make(map[string]bool)
	for _, channel := range channels {
		platform := strings.ToLower(strings.TrimSpace(channel.Platform))
		name := strings.TrimSpace(channel.ChannelID)
		if name == "" || live[platform] {
			continue
		}
		switch platform {
		case "twitch":
			// The Twitch live-session hash expires in 48h, but Helix
			// reconciliation renews it every 2m. Require a recent refresh,
			// not an old online event left over after a failed listener restart.
			key := "j2:chat:active:twitch:" + strings.ToLower(name)
			ttl, err := s.rdb.TTL(ctx, key).Result()
			if err != nil {
				return nil, err
			}
			if ttl > 48*time.Hour-5*time.Minute && ttl <= 48*time.Hour {
				id, err := s.rdb.HGet(ctx, key, "id").Result()
				if err != nil {
					return nil, err
				}
				if id != "" {
					live[platform] = true
				}
			}
		case "kick":
			// Kick's verified broadcast ID has a 90s TTL, refreshed every 45s.
			ttl, err := s.rdb.TTL(ctx, "j2:chat:active:kick:"+strings.ToLower(name)).Result()
			if err != nil {
				return nil, err
			}
			if ttl > 0 {
				live[platform] = true
			}
		case "youtube":
			// Each concurrent YouTube video has an independent short-lived key.
			iter := s.rdb.Scan(ctx, 0, "youtube:stream:active:"+name+":*", 64).Iterator()
			for iter.Next(ctx) {
				ttl, err := s.rdb.TTL(ctx, iter.Val()).Result()
				if err != nil {
					return nil, err
				}
				if ttl > 0 {
					live[platform] = true
					break
				}
			}
			if err := iter.Err(); err != nil {
				return nil, err
			}
		}
	}
	return live, nil
}
