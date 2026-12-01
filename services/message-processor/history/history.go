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

// Package history keeps every chat message an overlay received in
// j2_chat_history (migration 900), so the monitor view can search past chat.
//
// Writes never block the live path: Record and the deletion marks only queue
// work, and one goroutine drains the queue into PostgreSQL. A full queue drops
// the write and counts it, it never delays a publish.
package history

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/caesar/all-chat/services/message-processor/models"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"
)

// DefaultRetention is how long history is kept when CHAT_HISTORY_RETENTION_DAYS is unset.
const DefaultRetention = 30 * 24 * time.Hour

// queueSize bounds memory while PostgreSQL is slow or down.
const queueSize = 4096

// Execer is the part of a pgx pool the writer uses.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

type job struct {
	sql  string
	args []any
}

// Writer queues history writes and applies them in the background.
type Writer struct {
	db      Execer
	log     *zap.Logger
	queue   chan job
	dropped atomic.Int64
}

// NewWriter returns a writer; call Run to start applying writes.
func NewWriter(db Execer, log *zap.Logger) *Writer {
	if log == nil {
		log = zap.NewNop()
	}
	return &Writer{db: db, log: log, queue: make(chan job, queueSize)}
}

// Dropped is the number of writes lost to a full queue.
func (w *Writer) Dropped() int64 { return w.dropped.Load() }

func (w *Writer) enqueue(j job) {
	select {
	case w.queue <- j:
	default:
		if w.dropped.Add(1)%100 == 1 {
			w.log.Warn("chat history queue full, dropping writes", zap.Int64("dropped_total", w.dropped.Load()))
		}
	}
}

// Storable reports whether msg is a chat line worth keeping: events, system
// notices and empty messages are not.
func Storable(msg *models.UnifiedChatMessage) bool {
	if msg == nil || msg.Event != nil || msg.OverlayID == "" || msg.ID == "" {
		return false
	}
	if msg.Platform == "" || msg.Platform == "system" {
		return false
	}
	return strings.TrimSpace(msg.Message.Text) != "" || len(msg.Message.Attachments) > 0
}

const upsertSQL = `INSERT INTO j2_chat_history (overlay_id, message_id, platform, posted_at, author, body, payload)
VALUES ($1::uuid, $2, $3, $4, $5, $6, $7::jsonb)
ON CONFLICT (overlay_id, message_id) DO UPDATE
SET body = EXCLUDED.body, author = EXCLUDED.author, payload = EXCLUDED.payload`

// Record queues msg for storage. An update (same id) replaces the stored copy.
func (w *Writer) Record(msg *models.UnifiedChatMessage) {
	if w == nil || !Storable(msg) {
		return
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return
	}
	at := msg.Timestamp
	if at.IsZero() {
		at = time.Now()
	}
	author := msg.User.DisplayName
	if !strings.EqualFold(author, msg.User.Username) && msg.User.Username != "" {
		author += " " + msg.User.Username
	}
	w.enqueue(job{sql: upsertSQL, args: []any{
		msg.OverlayID, msg.ID, msg.Platform, at.UTC(), author, msg.Message.Text, string(payload),
	}})
}

// MarkDeleted flags one stored message as removed by a moderator. It stays
// visible in history, struck through, like it does in the live view.
func (w *Writer) MarkDeleted(overlayID, messageID string) {
	if w == nil || overlayID == "" || messageID == "" {
		return
	}
	w.enqueue(job{
		sql:  `UPDATE j2_chat_history SET deleted = TRUE WHERE overlay_id = $1::uuid AND message_id = $2`,
		args: []any{overlayID, messageID},
	})
}

// MarkUserDeleted flags a timed-out or banned chatter's messages from the last day.
func (w *Writer) MarkUserDeleted(overlayID, platform, userID string) {
	if w == nil || overlayID == "" || platform == "" || userID == "" {
		return
	}
	w.enqueue(job{
		sql: `UPDATE j2_chat_history SET deleted = TRUE
WHERE overlay_id = $1::uuid AND platform = $2 AND payload->'user'->>'id' = $3
AND posted_at > NOW() - INTERVAL '1 day'`,
		args: []any{overlayID, platform, userID},
	})
}

// ApplyDeletion turns a raw message_deletion event into the matching mark.
func (w *Writer) ApplyDeletion(overlayID string, raw *models.RawChatMessage) {
	if raw == nil || raw.EventType != "message_deletion" {
		return
	}
	str := func(k string) string { s, _ := raw.EventData[k].(string); return s }
	switch str("deletion_type") {
	case "single":
		w.MarkDeleted(overlayID, str("target_uuid"))
	case "batch":
		w.MarkUserDeleted(overlayID, raw.Platform, str("target_user_id"))
	}
}

// Run applies queued writes until ctx ends.
func (w *Writer) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-w.queue:
			wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if _, err := w.db.Exec(wctx, j.sql, j.args...); err != nil {
				w.log.Warn("chat history write failed", zap.Error(err))
			}
			cancel()
		}
	}
}

// RunRetention deletes history older than keep, now and then every hour.
func (w *Writer) RunRetention(ctx context.Context, keep time.Duration) {
	sweep := func() {
		sctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		tag, err := w.db.Exec(sctx, `DELETE FROM j2_chat_history WHERE posted_at < $1`, time.Now().Add(-keep).UTC())
		if err != nil {
			w.log.Warn("chat history retention sweep failed", zap.Error(err))
			return
		}
		if n := tag.RowsAffected(); n > 0 {
			w.log.Info("chat history retention sweep", zap.Int64("deleted", n))
		}
	}
	sweep()
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sweep()
		}
	}
}

// RetentionFromEnv parses CHAT_HISTORY_RETENTION_DAYS (1..365), else DefaultRetention.
func RetentionFromEnv(v string) time.Duration {
	if days, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && days >= 1 && days <= 365 {
		return time.Duration(days) * 24 * time.Hour
	}
	return DefaultRetention
}
