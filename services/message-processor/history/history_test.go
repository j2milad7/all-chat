package history

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/caesar/all-chat/services/message-processor/models"
	"github.com/jackc/pgx/v5/pgconn"
)

type fakeDB struct {
	mu    sync.Mutex
	calls []job
	done  chan struct{}
}

func (f *fakeDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.mu.Lock()
	f.calls = append(f.calls, job{sql: sql, args: args})
	f.mu.Unlock()
	if f.done != nil {
		f.done <- struct{}{}
	}
	return pgconn.NewCommandTag("UPDATE 0"), nil
}

func chat(text string) *models.UnifiedChatMessage {
	return &models.UnifiedChatMessage{
		ID: "m1", OverlayID: "6942a15f-6f78-457d-91be-2d8f9c61f874", Platform: "twitch",
		User:      models.UserInfo{ID: "u1", Username: "milad", DisplayName: "Milad"},
		Message:   models.MessageInfo{Text: text},
		Timestamp: time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC),
	}
}

func TestStorable(t *testing.T) {
	if !Storable(chat("hello")) {
		t.Fatal("plain chat must be stored")
	}
	if Storable(chat("   ")) {
		t.Fatal("empty chat must not be stored")
	}
	ev := chat("sub")
	ev.Event = &models.EventInfo{Type: "subscription"}
	if Storable(ev) {
		t.Fatal("events must not be stored")
	}
	sys := chat("notice")
	sys.Platform = "system"
	if Storable(sys) {
		t.Fatal("system notices must not be stored")
	}
}

func TestRecordQueuesUpsert(t *testing.T) {
	db := &fakeDB{done: make(chan struct{}, 1)}
	w := NewWriter(db, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	w.Record(chat("salam"))
	<-db.done
	c := db.calls[0]
	if !strings.Contains(c.sql, "ON CONFLICT (overlay_id, message_id) DO UPDATE") {
		t.Fatalf("expected upsert, got %s", c.sql)
	}
	if c.args[1] != "m1" || c.args[2] != "twitch" || c.args[4] != "Milad" || c.args[5] != "salam" {
		t.Fatalf("unexpected args %v", c.args[:6])
	}
	if !strings.Contains(c.args[6].(string), `"text":"salam"`) {
		t.Fatalf("payload must be the published message, got %s", c.args[6])
	}
}

func TestApplyDeletion(t *testing.T) {
	db := &fakeDB{}
	w := NewWriter(db, nil)
	w.ApplyDeletion("o", &models.RawChatMessage{EventType: "message_deletion",
		EventData: map[string]interface{}{"deletion_type": "single", "target_uuid": "m1"}})
	w.ApplyDeletion("o", &models.RawChatMessage{EventType: "message_deletion", Platform: "kick",
		EventData: map[string]interface{}{"deletion_type": "batch", "target_user_id": "u1"}})
	w.ApplyDeletion("o", &models.RawChatMessage{EventType: "message_deletion",
		EventData: map[string]interface{}{"deletion_type": "clear"}})
	if len(w.queue) != 2 {
		t.Fatalf("want single and batch marks queued, got %d", len(w.queue))
	}
	if j := <-w.queue; j.args[1] != "m1" {
		t.Fatalf("single deletion marks the target, got %v", j.args)
	}
	if j := <-w.queue; j.args[1] != "kick" || j.args[2] != "u1" {
		t.Fatalf("batch deletion marks the user, got %v", j.args)
	}
}

func TestNilWriterIsSafe(t *testing.T) {
	var w *Writer
	w.Record(chat("x"))
	w.ApplyDeletion("o", &models.RawChatMessage{EventType: "message_deletion",
		EventData: map[string]interface{}{"deletion_type": "single", "target_uuid": "m1"}})
}

func TestQueueFullDrops(t *testing.T) {
	w := NewWriter(&fakeDB{}, nil)
	for i := 0; i < queueSize+5; i++ {
		w.Record(chat("x"))
	}
	if w.Dropped() != 5 {
		t.Fatalf("want 5 dropped, got %d", w.Dropped())
	}
}

func TestRetentionFromEnv(t *testing.T) {
	cases := map[string]time.Duration{"": DefaultRetention, "7": 7 * 24 * time.Hour, "0": DefaultRetention, "abc": DefaultRetention, "400": DefaultRetention}
	for in, want := range cases {
		if got := RetentionFromEnv(in); got != want {
			t.Errorf("RetentionFromEnv(%q) = %v, want %v", in, got, want)
		}
	}
}
