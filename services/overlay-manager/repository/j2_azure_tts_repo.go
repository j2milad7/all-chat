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
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/caesar/all-chat/services/overlay-manager/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrAzureTTSNotFound is returned when the account has no Azure Speech key.
var ErrAzureTTSNotFound = errors.New("azure tts key not found")

// J2AzureTTSRepository owns the J2Stream fork's Azure Speech tables
// (migration 901): the per-account key and the per-overlay tts_token secret.
// Like TTSConfigRepository it only moves ciphertext; encryption happens in
// the handler.
type J2AzureTTSRepository struct {
	pool *pgxpool.Pool
}

// NewJ2AzureTTSRepository wraps the service's shared pool.
func NewJ2AzureTTSRepository(pool *pgxpool.Pool) *J2AzureTTSRepository {
	return &J2AzureTTSRepository{pool: pool}
}

// GetAzureKey returns the account's Azure Speech key row.
func (r *J2AzureTTSRepository) GetAzureKey(ctx context.Context, userID string) (*models.AzureTTSKey, error) {
	k := &models.AzureTTSKey{}
	err := r.pool.QueryRow(ctx,
		`SELECT user_id, encrypted_key, region, voice, updated_at FROM j2_azure_tts_keys WHERE user_id = $1`,
		userID,
	).Scan(&k.UserID, &k.EncryptedKey, &k.Region, &k.Voice, &k.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAzureTTSNotFound
		}
		return nil, fmt.Errorf("azure_tts_repo: get: %w", err)
	}
	return k, nil
}

// UpsertAzureKey saves the account's key, region and voice. A nil
// encryptedKey keeps the stored key (region/voice change only) and returns
// ErrAzureTTSNotFound when there is none to keep.
func (r *J2AzureTTSRepository) UpsertAzureKey(ctx context.Context, userID string, encryptedKey []byte, region, voice string) error {
	if encryptedKey == nil {
		tag, err := r.pool.Exec(ctx,
			`UPDATE j2_azure_tts_keys SET region = $2, voice = $3, updated_at = NOW() WHERE user_id = $1`,
			userID, region, voice)
		if err != nil {
			return fmt.Errorf("azure_tts_repo: update: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrAzureTTSNotFound
		}
		return nil
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO j2_azure_tts_keys (user_id, encrypted_key, region, voice)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id) DO UPDATE SET
			encrypted_key = EXCLUDED.encrypted_key,
			region = EXCLUDED.region,
			voice = EXCLUDED.voice,
			updated_at = NOW()`,
		userID, encryptedKey, region, voice)
	if err != nil {
		return fmt.Errorf("azure_tts_repo: upsert: %w", err)
	}
	return nil
}

// DeleteAzureKey removes the account's key. Deleting a missing key is not an error.
func (r *J2AzureTTSRepository) DeleteAzureKey(ctx context.Context, userID string) error {
	if _, err := r.pool.Exec(ctx, `DELETE FROM j2_azure_tts_keys WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("azure_tts_repo: delete: %w", err)
	}
	return nil
}

// GetOverlaySecret returns the overlay's tts_token secret, or nil when none was minted yet.
func (r *J2AzureTTSRepository) GetOverlaySecret(ctx context.Context, overlayID string) ([]byte, error) {
	var secret []byte
	err := r.pool.QueryRow(ctx,
		`SELECT signing_secret FROM j2_overlay_tts_secrets WHERE overlay_id = $1`, overlayID,
	).Scan(&secret)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("azure_tts_repo: get secret: %w", err)
	}
	return secret, nil
}

// EnsureOverlaySecret returns the overlay's tts_token secret, minting one on first use.
func (r *J2AzureTTSRepository) EnsureOverlaySecret(ctx context.Context, overlayID string) ([]byte, error) {
	fresh, err := newSigningSecret()
	if err != nil {
		return nil, err
	}
	var secret []byte
	err = r.pool.QueryRow(ctx, `
		INSERT INTO j2_overlay_tts_secrets (overlay_id, signing_secret) VALUES ($1, $2)
		ON CONFLICT (overlay_id) DO UPDATE SET overlay_id = EXCLUDED.overlay_id
		RETURNING signing_secret`, overlayID, fresh).Scan(&secret)
	if err != nil {
		return nil, fmt.Errorf("azure_tts_repo: ensure secret: %w", err)
	}
	return secret, nil
}

// RotateOverlaySecret replaces the overlay's tts_token secret, invalidating
// every OBS URL minted from the old one.
func (r *J2AzureTTSRepository) RotateOverlaySecret(ctx context.Context, overlayID string) ([]byte, error) {
	fresh, err := newSigningSecret()
	if err != nil {
		return nil, err
	}
	_, err = r.pool.Exec(ctx, `
		INSERT INTO j2_overlay_tts_secrets (overlay_id, signing_secret) VALUES ($1, $2)
		ON CONFLICT (overlay_id) DO UPDATE SET signing_secret = EXCLUDED.signing_secret, created_at = NOW()`,
		overlayID, fresh)
	if err != nil {
		return nil, fmt.Errorf("azure_tts_repo: rotate secret: %w", err)
	}
	return fresh, nil
}

func newSigningSecret() ([]byte, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("azure_tts_repo: generate signing secret: %w", err)
	}
	return secret, nil
}
