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

package handlers

// J2Stream fork: owner-only chat history for the monitor view's History panel.
// message-processor writes j2_chat_history (migration 900) and prunes it after
// CHAT_HISTORY_RETENTION_DAYS; this endpoint only reads it.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// HistoryDB is the part of a pgx pool the history handler uses.
type HistoryDB interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// ChatHistoryHandler serves GET /api/v1/overlays/:id/history.
type ChatHistoryHandler struct{ db HistoryDB }

// NewChatHistoryHandler creates the handler.
func NewChatHistoryHandler(db HistoryDB) *ChatHistoryHandler { return &ChatHistoryHandler{db: db} }

// HistoryQuery is a parsed, validated history request.
type HistoryQuery struct {
	OverlayID uuid.UUID
	Search    string
	Platform  string
	From      *time.Time
	To        *time.Time
	BeforeAt  *time.Time
	BeforeID  string
	Limit     int
}

const (
	historyDefaultLimit = 100
	historyMaxLimit     = 200
	historyMaxSearch    = 200
)

// ParseHistoryQuery validates the query string. from/to accept RFC 3339 or a
// plain date (YYYY-MM-DD, taken as UTC; "to" then covers the whole day).
func ParseHistoryQuery(overlayID string, get func(string) string) (HistoryQuery, error) {
	var q HistoryQuery
	id, err := uuid.Parse(overlayID)
	if err != nil {
		return q, fmt.Errorf("invalid overlay id")
	}
	q.OverlayID = id
	q.Search = strings.TrimSpace(get("q"))
	if len([]rune(q.Search)) > historyMaxSearch {
		return q, fmt.Errorf("search is too long")
	}
	q.Platform = strings.ToLower(strings.TrimSpace(get("platform")))
	if len(q.Platform) > 32 {
		return q, fmt.Errorf("invalid platform")
	}
	q.Limit = historyDefaultLimit
	if raw := get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > historyMaxLimit {
			return q, fmt.Errorf("limit must be between 1 and %d", historyMaxLimit)
		}
		q.Limit = n
	}
	parse := func(name string, endOfDay bool) (*time.Time, error) {
		raw := strings.TrimSpace(get(name))
		if raw == "" {
			return nil, nil
		}
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return &t, nil
		}
		t, err := time.Parse("2006-01-02", raw)
		if err != nil {
			return nil, fmt.Errorf("invalid %s", name)
		}
		if endOfDay {
			t = t.Add(24*time.Hour - time.Nanosecond)
		}
		return &t, nil
	}
	if q.From, err = parse("from", false); err != nil {
		return q, err
	}
	if q.To, err = parse("to", true); err != nil {
		return q, err
	}
	if q.BeforeAt, err = parse("before_at", false); err != nil {
		return q, err
	}
	q.BeforeID = get("before_id")
	if (q.BeforeAt == nil) != (q.BeforeID == "") {
		return q, fmt.Errorf("before_at and before_id go together")
	}
	return q, nil
}

// likePattern escapes LIKE wildcards so a search for "100%" matches literally.
func likePattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(s) + "%"
}

// BuildHistorySQL returns the page query, newest first, one row more than the
// limit so the caller can tell whether an older page exists.
func BuildHistorySQL(q HistoryQuery) (string, []any) {
	args := []any{q.OverlayID}
	where := []string{"overlay_id = $1"}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "?", fmt.Sprintf("$%d", len(args))))
	}
	if q.Search != "" {
		add(`(body ILIKE ? OR author ILIKE ?)`, likePattern(q.Search))
	}
	if q.Platform != "" {
		add(`platform = ?`, q.Platform)
	}
	if q.From != nil {
		add(`posted_at >= ?`, *q.From)
	}
	if q.To != nil {
		add(`posted_at <= ?`, *q.To)
	}
	if q.BeforeAt != nil {
		args = append(args, *q.BeforeAt, q.BeforeID)
		where = append(where, fmt.Sprintf("(posted_at, message_id) < ($%d, $%d)", len(args)-1, len(args)))
	}
	args = append(args, q.Limit+1)
	sql := `SELECT payload, deleted, posted_at, message_id FROM j2_chat_history WHERE ` +
		strings.Join(where, " AND ") +
		fmt.Sprintf(` ORDER BY posted_at DESC, message_id DESC LIMIT $%d`, len(args))
	return sql, args
}

// Handle serves one page of history to the overlay's owner.
func (h *ChatHistoryHandler) Handle(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	q, err := ParseHistoryQuery(c.Param("id"), c.Query)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	userID, err := uuid.Parse(c.GetString("user_id"))
	if err != nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "streamer login required"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	var owns bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM overlays WHERE id = $1 AND user_id = $2)`,
		q.OverlayID, userID).Scan(&owns); err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "history unavailable"})
		return
	}
	if !owns {
		c.JSON(http.StatusNotFound, gin.H{"error": "overlay not found"})
		return
	}

	sql, args := BuildHistorySQL(q)
	rows, err := h.db.Query(ctx, sql, args...)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "history unavailable"})
		return
	}
	defer rows.Close()
	type entry struct {
		Message json.RawMessage `json:"message"`
		Deleted bool            `json:"deleted"`
		at      time.Time
		id      string
	}
	messages := make([]entry, 0, q.Limit+1)
	for rows.Next() {
		var e entry
		var payload []byte
		if err := rows.Scan(&payload, &e.Deleted, &e.at, &e.id); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "history unavailable"})
			return
		}
		e.Message = payload
		messages = append(messages, e)
	}
	if rows.Err() != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "history unavailable"})
		return
	}
	var next any
	if len(messages) > q.Limit {
		messages = messages[:q.Limit]
		// The cursor is the last row returned, not the extra one fetched.
		last := messages[q.Limit-1]
		next = gin.H{"before_id": last.id, "before_at": last.at.UTC().Format(time.RFC3339Nano)}
	}
	c.JSON(http.StatusOK, gin.H{"messages": messages, "next": next})
}
