package main

import (
	"context"
	"testing"
	"time"

	"github.com/caesar/all-chat/services/message-processor/models"
	"github.com/caesar/all-chat/services/message-processor/ytlive"
)

func TestTagYouTubeLive(t *testing.T) {
	titles := ytlive.New(func(context.Context, string) (string, error) { return "Ali plays GTA", nil })
	raw := &models.RawChatMessage{Platform: "youtube", StreamID: "dQw4w9WgXcQ"}
	msg := &models.UnifiedChatMessage{}
	tagYouTubeLive(msg, raw, titles)
	if msg.Metadata["youtube_video_id"] != "dQw4w9WgXcQ" {
		t.Fatalf("video id not tagged: %v", msg.Metadata)
	}
	deadline := time.Now().Add(2 * time.Second)
	for titles.Get("dQw4w9WgXcQ") == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	msg = &models.UnifiedChatMessage{Metadata: map[string]interface{}{"is_owner": true}}
	tagYouTubeLive(msg, raw, titles)
	if msg.Metadata["youtube_live_title"] != "Ali plays GTA" || msg.Metadata["is_owner"] != true {
		t.Fatalf("title not tagged: %v", msg.Metadata)
	}

	other := &models.UnifiedChatMessage{}
	tagYouTubeLive(other, &models.RawChatMessage{Platform: "twitch", StreamID: "dQw4w9WgXcQ"}, titles)
	if other.Metadata != nil {
		t.Fatal("only YouTube messages are tagged")
	}
}
