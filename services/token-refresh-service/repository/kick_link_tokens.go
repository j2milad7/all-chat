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

package repository

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"go.uber.org/zap"
	"golang.org/x/oauth2"
)

// QueryGetExpiringKickLinkTokens selects expiring Kick credentials from
// kick_oauth_tokens: the tokens kick-listener reads (it only uses rows with
// expiry > NOW()) and the linked Kick credential of non-Kick-login accounts.
// Same bounded 48-hour recovery window as the other token sources. Rows are
// keyed by their serial id because one user may hold several channel rows.
const QueryGetExpiringKickLinkTokens = `
	SELECT id, user_id, channel_id, access_token, refresh_token, expiry, encryption_version
	FROM kick_oauth_tokens
	WHERE (
	    (expiry < $1 AND expiry > NOW())
	    OR (expiry BETWEEN NOW() - INTERVAL '48 hours' AND NOW())
	  )
	  AND refresh_token IS NOT NULL
	  AND refresh_token != ''
	ORDER BY expiry ASC
	LIMIT $2
`

// GetExpiringKickLinkTokens returns kick_oauth_tokens rows expiring within the
// given duration. ID carries the row id, ChannelID the channel slug, and
// StoredRefreshToken the refresh token exactly as stored, so the write-back
// can detect a concurrent refresh by another service.
func (r *TokenRepository) GetExpiringKickLinkTokens(ctx context.Context, expiresWithin time.Duration, limit int) ([]*ExpiringToken, error) {
	rows, err := r.db.Query(ctx, QueryGetExpiringKickLinkTokens, time.Now().Add(expiresWithin), limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query expiring Kick tokens: %w", err)
	}
	defer rows.Close()

	var tokens []*ExpiringToken
	for rows.Next() {
		var (
			token             ExpiringToken
			rowID             int64
			userID            string
			encAccess         string
			encRefresh        string
			encryptionVersion int
		)
		if err := rows.Scan(&rowID, &userID, &token.ChannelID, &encAccess, &encRefresh, &token.ExpiresAt, &encryptionVersion); err != nil {
			r.logger.Warn("Failed to scan Kick token row", zap.Error(err))
			continue
		}
		token.ID = strconv.FormatInt(rowID, 10)
		token.StoredRefreshToken = encRefresh

		// encryption_version 0 marks legacy plaintext rows (D-16).
		token.AccessToken, token.RefreshToken = encAccess, encRefresh
		if encryptionVersion >= 1 {
			if token.AccessToken, err = r.decryptToken(encAccess); err == nil {
				token.RefreshToken, err = r.decryptToken(encRefresh)
			}
			if err != nil {
				r.logger.Warn("Failed to decrypt Kick token",
					zap.String("row_id", token.ID),
					zap.String("channel_id", token.ChannelID),
					zap.Error(err),
				)
				continue
			}
		}

		token.Username = token.ChannelID
		token.SessionID = userID
		token.TokenType = "kick_link"
		token.Platform = "kick"
		tokens = append(tokens, &token)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating Kick token rows: %w", err)
	}
	return tokens, nil
}

// UpdateKickLinkTokens writes a refreshed token pair back to a kick_oauth_tokens
// row, encrypted (encryption_version 1) when a cipher is configured. It only
// writes while the row still holds the refresh token that was used, so a newer
// pair stored meanwhile by auth-service or moderation-service is never replaced.
func (r *TokenRepository) UpdateKickLinkTokens(ctx context.Context, rowID, storedRefreshToken string, token *oauth2.Token) error {
	if token.RefreshToken == "" {
		return fmt.Errorf("refusing to store a Kick token without a refresh token")
	}
	encAccess, err := r.encryptToken(token.AccessToken)
	if err != nil {
		return fmt.Errorf("failed to encrypt access token: %w", err)
	}
	encRefresh, err := r.encryptToken(token.RefreshToken)
	if err != nil {
		return fmt.Errorf("failed to encrypt refresh token: %w", err)
	}
	version := 0
	if r.cipher != nil {
		version = 1
	}

	result, err := r.db.Exec(ctx, `
		UPDATE kick_oauth_tokens
		SET access_token = $3, refresh_token = $4, expiry = $5,
		    encryption_version = $6, updated_at = NOW()
		WHERE id = $1::int AND refresh_token = $2`,
		rowID, storedRefreshToken, encAccess, encRefresh, token.Expiry.UTC(), version)
	if err != nil {
		return fmt.Errorf("failed to update Kick tokens: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("Kick token row %s was deleted or refreshed concurrently", rowID)
	}
	return nil
}

// MarkKickLinkTokenPermanentlyFailed clears a refresh token that Kick rejected
// as invalid, removing the row from future batches until the user reconnects
// Kick. Unlike other sources the expiry is left alone: kick-listener picks the
// row with the latest expiry, so pushing it forward would make it prefer a
// dead credential. A row refreshed concurrently by another service is skipped.
func (r *TokenRepository) MarkKickLinkTokenPermanentlyFailed(ctx context.Context, rowID, storedRefreshToken string) error {
	_, err := r.db.Exec(ctx, `
		UPDATE kick_oauth_tokens
		SET refresh_token = '', updated_at = NOW()
		WHERE id = $1::int AND refresh_token = $2`,
		rowID, storedRefreshToken)
	if err != nil {
		return fmt.Errorf("failed to mark Kick token permanently failed: %w", err)
	}
	return nil
}
