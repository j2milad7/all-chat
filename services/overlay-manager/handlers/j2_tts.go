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

// J2Stream fork: Azure Speech as a third TTS provider, plus one speak
// endpoint that every player (OBS overlay, monitor view, editor preview)
// shares.
//
// The speak endpoint caches the synthesized audio in Redis for a short
// while, keyed on the overlay, provider, voice, rate, pitch and text. When
// the OBS overlay and the monitor view ask for the same message, only the
// first request reaches the provider; the other waits on a Redis lock and
// gets the same audio. That keeps an Azure free tier (characters per month)
// from being spent twice for one message.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/caesar/all-chat/services/overlay-manager/models"
	"github.com/caesar/all-chat/services/overlay-manager/repository"
	ttspkg "github.com/caesar/all-chat/services/overlay-manager/tts"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

const (
	// j2TTSAudioTTL is how long synthesized audio stays shared. Long enough
	// for a second player to ask for the same message, short enough that
	// Redis never holds much audio.
	j2TTSAudioTTL = 2 * time.Minute
	// j2TTSLockTTL bounds how long a crashed synthesizer can hold the lock.
	j2TTSLockTTL = 20 * time.Second
	// j2TTSWaitMax is how long a second player waits for the first one's audio.
	j2TTSWaitMax = 15 * time.Second
	// j2TTSWaitStep is the polling interval while waiting.
	j2TTSWaitStep = 100 * time.Millisecond
	// maxTTSAudioBytes caps a buffered provider response.
	maxTTSAudioBytes = 10 << 20
	// azureOutputFormat is MP3, which every browser plays through <audio>.
	azureOutputFormat = "audio-24khz-48kbitrate-mono-mp3"
)

var (
	validAzureRegionRe = regexp.MustCompile(`^[a-z0-9]{2,40}$`)
	// Azure short names: "fa-IR-FaridNeural", "en-US-Ava:DragonHDLatestNeural".
	validAzureVoiceRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_-]{2,120}$`)
)

// azureTTSStore is the narrow surface of repository.J2AzureTTSRepository.
type azureTTSStore interface {
	GetAzureKey(ctx context.Context, userID string) (*models.AzureTTSKey, error)
	UpsertAzureKey(ctx context.Context, userID string, encryptedKey []byte, region, voice string) error
	DeleteAzureKey(ctx context.Context, userID string) error
	GetOverlaySecret(ctx context.Context, overlayID string) ([]byte, error)
	EnsureOverlaySecret(ctx context.Context, overlayID string) ([]byte, error)
	RotateOverlaySecret(ctx context.Context, overlayID string) ([]byte, error)
}

// overlayLookup resolves an overlay without an owner (token path) and with one.
type overlayLookup interface {
	GetByID(ctx context.Context, id string) (*models.Overlay, error)
	GetByIDAndUserID(ctx context.Context, id, userID string) (*models.Overlay, error)
}

// J2TTSHandler serves the fork's Azure endpoints and the shared speak endpoint.
// It reuses TTSHandler for the cipher, the ElevenLabs row and the rate limit.
type J2TTSHandler struct {
	tts      *TTSHandler
	store    azureTTSStore
	overlays overlayLookup
	rdb      redis.Cmdable
	// azureBaseURL builds the Azure Speech host for a region. Tests override it.
	azureBaseURL func(region string) string
}

// NewJ2TTSHandler wires the fork handler. rdb may be nil (no sharing).
func NewJ2TTSHandler(tts *TTSHandler, store azureTTSStore, overlays overlayLookup, rdb redis.Cmdable) *J2TTSHandler {
	return &J2TTSHandler{
		tts:      tts,
		store:    store,
		overlays: overlays,
		rdb:      rdb,
		azureBaseURL: func(region string) string {
			return fmt.Sprintf("https://%s.tts.speech.microsoft.com", region)
		},
	}
}

func (h *J2TTSHandler) log() *zap.Logger { return h.tts.logger }

// ---- account key endpoints -------------------------------------------------

// obsURL returns the overlay's OBS URL. The tts_token is signed with the
// ElevenLabs row's secret when the overlay has one (so URLs already pasted
// into OBS keep working), otherwise with the fork's per-overlay secret.
func (h *J2TTSHandler) obsURL(ctx context.Context, overlayID string) (string, error) {
	secret, err := h.signingSecret(ctx, overlayID, true)
	if err != nil {
		return "", err
	}
	token, err := ttspkg.SignOverlayToken(overlayID, secret)
	if err != nil {
		return "", err
	}
	return h.tts.buildOBSURL(overlayID, token), nil
}

func (h *J2TTSHandler) signingSecret(ctx context.Context, overlayID string, mint bool) ([]byte, error) {
	cfg, err := h.tts.repo.GetByOverlayID(ctx, overlayID)
	if err == nil {
		return cfg.SigningSecret, nil
	}
	if !errors.Is(err, repository.ErrTTSConfigNotFound) {
		return nil, err
	}
	if mint {
		return h.store.EnsureOverlaySecret(ctx, overlayID)
	}
	return h.store.GetOverlaySecret(ctx, overlayID)
}

// HandleGetAzure handles GET /:id/azure-tts:
//
//	{"configured": bool, "region": "...", "voice": "...", "obs_url": "..."}
//
// The key itself is never returned.
func (h *J2TTSHandler) HandleGetAzure(c *gin.Context) {
	userID, overlayID, ok := h.tts.checkOwnership(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	resp := gin.H{"configured": false}
	key, err := h.store.GetAzureKey(ctx, userID)
	switch {
	case err == nil:
		resp["configured"] = true
		resp["region"] = key.Region
		resp["voice"] = key.Voice
	case errors.Is(err, repository.ErrAzureTTSNotFound):
	default:
		h.log().Error("azure tts get: load failed", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load azure tts key"})
		return
	}
	obs, err := h.obsURL(ctx, overlayID)
	if err != nil {
		h.log().Error("azure tts get: obs url failed", zap.String("overlay_id", overlayID), zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to mint token"})
		return
	}
	resp["obs_url"] = obs
	c.JSON(http.StatusOK, resp)
}

// HandleSaveAzure handles PUT /:id/azure-tts. Body {key?, region, voice}.
// An empty key keeps the saved one. A new key is checked against Azure
// (voice list) before it is stored, so a typo is caught at save time.
func (h *J2TTSHandler) HandleSaveAzure(c *gin.Context) {
	userID, _, ok := h.tts.checkOwnership(c)
	if !ok {
		return
	}
	var req struct {
		Key    string `json:"key"`
		Region string `json:"region"`
		Voice  string `json:"voice"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	region := strings.ToLower(strings.TrimSpace(req.Region))
	voice := strings.TrimSpace(req.Voice)
	key := strings.TrimSpace(req.Key)
	if !validAzureRegionRe.MatchString(region) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "region is invalid (e.g. westeurope)"})
		return
	}
	if !validAzureVoiceRe.MatchString(voice) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "voice is invalid (e.g. fa-IR-FaridNeural)"})
		return
	}
	ctx := c.Request.Context()

	var encrypted []byte
	if key != "" {
		if _, status, err := h.azureVoices(ctx, key, region); err != nil {
			h.writeAzureError(c, status, err)
			return
		}
		enc, err := h.tts.cipher.EncryptString(key)
		if err != nil {
			h.log().Error("azure tts save: encrypt failed", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to secure key"})
			return
		}
		encrypted = []byte(enc)
	}
	if err := h.store.UpsertAzureKey(ctx, userID, encrypted, region, voice); err != nil {
		if errors.Is(err, repository.ErrAzureTTSNotFound) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "key is required"})
			return
		}
		h.log().Error("azure tts save: persist failed", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save azure tts key"})
		return
	}
	h.log().Info("azure tts key saved", zap.String("region", region), zap.String("voice", voice))
	c.JSON(http.StatusOK, gin.H{"status": "saved", "region": region, "voice": voice})
}

// HandleDeleteAzure handles DELETE /:id/azure-tts (removes the account key).
func (h *J2TTSHandler) HandleDeleteAzure(c *gin.Context) {
	userID, _, ok := h.tts.checkOwnership(c)
	if !ok {
		return
	}
	if err := h.store.DeleteAzureKey(c.Request.Context(), userID); err != nil {
		h.log().Error("azure tts delete failed", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete azure tts key"})
		return
	}
	c.Status(http.StatusNoContent)
}

// azureVoice is the trimmed voice-list entry returned to the editor.
type azureVoice struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Locale      string `json:"locale"`
	LocaleName  string `json:"locale_name"`
	Gender      string `json:"gender"`
}

// HandleAzureVoices handles POST /:id/azure-tts/voices. Body {key?, region?}:
// a typed key (before the first save) or the saved one.
func (h *J2TTSHandler) HandleAzureVoices(c *gin.Context) {
	userID, _, ok := h.tts.checkOwnership(c)
	if !ok {
		return
	}
	var req struct {
		Key    string `json:"key"`
		Region string `json:"region"`
	}
	_ = c.ShouldBindJSON(&req)
	key := strings.TrimSpace(req.Key)
	region := strings.ToLower(strings.TrimSpace(req.Region))
	if key == "" || region == "" {
		saved, plainKey, err := h.loadAzureKey(c.Request.Context(), userID)
		if err != nil {
			if errors.Is(err, repository.ErrAzureTTSNotFound) {
				c.JSON(http.StatusBadRequest, gin.H{"error": "key is required"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load azure tts key"})
			return
		}
		if key == "" {
			key = plainKey
		}
		if region == "" {
			region = saved.Region
		}
	}
	if !validAzureRegionRe.MatchString(region) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "region is invalid (e.g. westeurope)"})
		return
	}
	voices, status, err := h.azureVoices(c.Request.Context(), key, region)
	if err != nil {
		h.writeAzureError(c, status, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"voices": voices})
}

// HandleRotateToken handles POST /:id/azure-tts/rotate-token: a new OBS URL
// for overlays without an ElevenLabs row (those rotate via /tts-config).
func (h *J2TTSHandler) HandleRotateToken(c *gin.Context) {
	_, overlayID, ok := h.tts.checkOwnership(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := h.tts.repo.GetByOverlayID(ctx, overlayID); err == nil {
		h.tts.HandleRotateToken(c)
		return
	}
	secret, err := h.store.RotateOverlaySecret(ctx, overlayID)
	if err != nil {
		h.log().Error("azure tts rotate failed", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to rotate token"})
		return
	}
	token, err := ttspkg.SignOverlayToken(overlayID, secret)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to mint token"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"obs_url": h.tts.buildOBSURL(overlayID, token)})
}

func (h *J2TTSHandler) loadAzureKey(ctx context.Context, userID string) (*models.AzureTTSKey, string, error) {
	saved, err := h.store.GetAzureKey(ctx, userID)
	if err != nil {
		return nil, "", err
	}
	plain, err := h.tts.cipher.DecryptString(string(saved.EncryptedKey))
	if err != nil {
		return nil, "", fmt.Errorf("decrypt azure key: %w", err)
	}
	return saved, plain, nil
}

// writeAzureError maps an Azure failure to a response. A rejected key is
// 422, never 401: the frontend treats 401 as an expired session.
func (h *J2TTSHandler) writeAzureError(c *gin.Context, status int, err error) {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": "Azure rejected the key. Check that the key and the region belong to the same Speech resource.",
			"code":  "invalid_key",
		})
	case http.StatusTooManyRequests:
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "Azure is throttling requests, try again shortly."})
	default:
		h.log().Warn("azure tts: upstream error", zap.Int("status", status), zap.Error(err))
		c.JSON(http.StatusBadGateway, gin.H{"error": "Azure Speech is not reachable"})
	}
}

// azureVoices lists the region's voices. It costs no characters, so it is
// also the key check.
func (h *J2TTSHandler) azureVoices(ctx context.Context, key, region string) ([]azureVoice, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		h.azureBaseURL(region)+"/cognitiveservices/voices/list", nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Ocp-Apim-Subscription-Key", key)
	resp, err := h.tts.httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, resp.StatusCode, fmt.Errorf("azure voices: status %d", resp.StatusCode)
	}
	var raw []struct {
		ShortName   string `json:"ShortName"`
		DisplayName string `json:"DisplayName"`
		LocalName   string `json:"LocalName"`
		Locale      string `json:"Locale"`
		LocaleName  string `json:"LocaleName"`
		Gender      string `json:"Gender"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxTTSAudioBytes)).Decode(&raw); err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("azure voices: decode: %w", err)
	}
	out := make([]azureVoice, 0, len(raw))
	for _, v := range raw {
		name := v.DisplayName
		if name == "" {
			name = v.LocalName
		}
		out = append(out, azureVoice{Name: v.ShortName, DisplayName: name, Locale: v.Locale, LocaleName: v.LocaleName, Gender: v.Gender})
	}
	return out, http.StatusOK, nil
}

// ---- speak -----------------------------------------------------------------

type speakRequest struct {
	Text     string  `json:"text"`
	Provider string  `json:"provider"`
	Rate     float64 `json:"rate"`
	Pitch    float64 `json:"pitch"`
}

// upstreamError carries the provider's HTTP status.
type upstreamError struct {
	status int
	msg    string
}

func (e *upstreamError) Error() string { return e.msg }

// HandleSpeakToken handles POST /:id/tts/speak for the OBS overlay, which
// carries the overlay's tts_token as Authorization: Bearer.
func (h *J2TTSHandler) HandleSpeakToken(c *gin.Context) {
	overlayID := c.Param("id")
	ctx := c.Request.Context()
	overlay, err := h.overlays.GetByID(ctx, overlayID)
	if err != nil || overlay == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	token := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
	if !h.tokenValid(ctx, overlayID, token) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	h.speak(c, overlay)
}

// tokenValid accepts a token signed with either the ElevenLabs row's secret
// or the fork's per-overlay secret.
func (h *J2TTSHandler) tokenValid(ctx context.Context, overlayID, token string) bool {
	if token == "" {
		return false
	}
	if cfg, err := h.tts.repo.GetByOverlayID(ctx, overlayID); err == nil {
		if ttspkg.VerifyOverlayToken(token, overlayID, cfg.SigningSecret) == nil {
			return true
		}
	}
	secret, err := h.store.GetOverlaySecret(ctx, overlayID)
	return err == nil && secret != nil && ttspkg.VerifyOverlayToken(token, overlayID, secret) == nil
}

// HandleSpeakOwner handles POST /:id/tts/speak-owner for the signed-in
// owner (monitor view, editor preview).
func (h *J2TTSHandler) HandleSpeakOwner(c *gin.Context) {
	uid, _ := c.Get("user_id")
	userID, _ := uid.(string)
	if userID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	overlay, err := h.overlays.GetByIDAndUserID(c.Request.Context(), c.Param("id"), userID)
	if err != nil || overlay == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "overlay not found"})
		return
	}
	h.speak(c, overlay)
}

func (h *J2TTSHandler) speak(c *gin.Context, overlay *models.Overlay) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxTTSBodyBytes)
	var req speakRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "text is required"})
		return
	}
	if r := []rune(text); len(r) > maxTTSText {
		text = string(r[:maxTTSText])
	}
	rate := clampFloat(req.Rate, 0.5, 2, 1)
	pitch := clampFloat(req.Pitch, 0, 2, 1)
	ctx := c.Request.Context()

	var voice string
	var synth func(context.Context) ([]byte, error)
	switch req.Provider {
	case "azure":
		saved, key, err := h.loadAzureKey(ctx, overlay.UserID)
		if err != nil {
			if errors.Is(err, repository.ErrAzureTTSNotFound) {
				c.JSON(http.StatusConflict, gin.H{"error": "Azure Speech is not set up"})
				return
			}
			h.log().Error("tts speak: azure key load failed", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
			return
		}
		voice = saved.Region + "/" + saved.Voice
		synth = func(ctx context.Context) ([]byte, error) {
			return h.synthAzure(ctx, key, saved.Region, saved.Voice, text, rate, pitch)
		}
	case "elevenlabs":
		cfg, err := h.tts.repo.GetByOverlayID(ctx, overlay.ID)
		if err != nil {
			c.JSON(http.StatusConflict, gin.H{"error": "ElevenLabs is not set up"})
			return
		}
		key, err := h.tts.cipher.DecryptString(string(cfg.EncryptedAPIKey))
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
			return
		}
		if _, ok := validateAndEscapeVoiceID(cfg.VoiceID); !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": "stored voice_id is invalid"})
			return
		}
		voice = cfg.VoiceID
		synth = func(ctx context.Context) ([]byte, error) {
			return h.synthElevenLabs(ctx, key, cfg.VoiceID, text)
		}
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "provider must be azure or elevenlabs"})
		return
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%.2f\x00%.2f\x00%s", req.Provider, voice, rate, pitch, text)))
	cacheKey := overlay.ID + ":" + hex.EncodeToString(sum[:])

	audio, err := h.shared(ctx, cacheKey, func(ctx context.Context) ([]byte, error) {
		// Only a real provider call counts against the overlay's rate limit.
		if !h.tts.checkRateLimit(overlay.ID) {
			return nil, &upstreamError{status: http.StatusTooManyRequests, msg: "rate limit exceeded"}
		}
		return synth(ctx)
	})
	if err != nil {
		status := http.StatusBadGateway
		var ue *upstreamError
		if errors.As(err, &ue) && ue.status == http.StatusTooManyRequests {
			status = http.StatusTooManyRequests
		}
		h.log().Warn("tts speak failed", zap.String("overlay_id", overlay.ID),
			zap.String("provider", req.Provider), zap.Error(err))
		c.JSON(status, gin.H{"error": "speech synthesis failed"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "audio/mpeg", audio)
}

// shared returns the cached audio for key, or runs synth once across every
// replica and player asking for the same key at the same time.
func (h *J2TTSHandler) shared(ctx context.Context, key string, synth func(context.Context) ([]byte, error)) ([]byte, error) {
	if h.rdb == nil {
		return synth(ctx)
	}
	audioKey := "j2:tts:audio:" + key
	lockKey := "j2:tts:lock:" + key
	if b, err := h.rdb.Get(ctx, audioKey).Bytes(); err == nil {
		return b, nil
	}
	won, err := h.rdb.SetNX(ctx, lockKey, "1", j2TTSLockTTL).Result()
	if err != nil {
		// Redis trouble must not silence TTS.
		return synth(ctx)
	}
	if !won {
		deadline := time.Now().Add(j2TTSWaitMax)
		for time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(j2TTSWaitStep):
			}
			if b, err := h.rdb.Get(ctx, audioKey).Bytes(); err == nil {
				return b, nil
			}
			if n, err := h.rdb.Exists(ctx, lockKey).Result(); err == nil && n == 0 {
				break // the first request failed; try ourselves
			}
		}
		if b, err := h.rdb.Get(ctx, audioKey).Bytes(); err == nil {
			return b, nil
		}
	}
	audio, err := synth(ctx)
	if err == nil {
		_ = h.rdb.Set(context.WithoutCancel(ctx), audioKey, audio, j2TTSAudioTTL).Err()
	}
	if won {
		_ = h.rdb.Del(context.WithoutCancel(ctx), lockKey).Err()
	}
	return audio, err
}

// synthAzure calls Azure Speech's REST text-to-speech endpoint.
func (h *J2TTSHandler) synthAzure(ctx context.Context, key, region, voice, text string, rate, pitch float64) ([]byte, error) {
	ssml := azureSSML(voice, text, rate, pitch)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		h.azureBaseURL(region)+"/cognitiveservices/v1", strings.NewReader(ssml))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Ocp-Apim-Subscription-Key", key)
	req.Header.Set("Content-Type", "application/ssml+xml")
	req.Header.Set("X-Microsoft-OutputFormat", azureOutputFormat)
	req.Header.Set("User-Agent", "all-chat-overlay-manager")
	return readAudio(h.tts.httpClient, req, "azure")
}

// synthElevenLabs buffers an ElevenLabs stream so it can be shared.
func (h *J2TTSHandler) synthElevenLabs(ctx context.Context, key, voiceID, text string) ([]byte, error) {
	escaped, _ := validateAndEscapeVoiceID(voiceID)
	body, _ := json.Marshal(map[string]interface{}{"text": text, "model_id": ttsModel})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("%s/v1/text-to-speech/%s/stream", h.tts.elevenLabsBaseURL, escaped), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("xi-api-key", key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "audio/mpeg")
	return readAudio(h.tts.httpClient, req, "elevenlabs")
}

func readAudio(client *http.Client, req *http.Request, provider string) ([]byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, &upstreamError{status: resp.StatusCode,
			msg: fmt.Sprintf("%s: status %d: %s", provider, resp.StatusCode, strings.TrimSpace(string(snippet)))}
	}
	audio, err := io.ReadAll(io.LimitReader(resp.Body, maxTTSAudioBytes))
	if err != nil {
		return nil, err
	}
	if len(audio) == 0 {
		return nil, &upstreamError{status: http.StatusBadGateway, msg: provider + ": empty audio"}
	}
	return audio, nil
}

// azureSSML builds the SSML document. The voice's own locale (the first two
// parts of its short name) is the document language; a Persian voice reads
// English words in the same message too.
func azureSSML(voice, text string, rate, pitch float64) string {
	locale := "en-US"
	if parts := strings.SplitN(voice, "-", 3); len(parts) == 3 {
		locale = parts[0] + "-" + parts[1]
	}
	return fmt.Sprintf(
		`<speak version="1.0" xmlns="http://www.w3.org/2001/10/synthesis" xml:lang="%s"><voice name="%s"><prosody rate="%s" pitch="%s">%s</prosody></voice></speak>`,
		xmlEscape(locale), xmlEscape(voice), percent((rate-1)*100), percent((pitch-1)*50), xmlEscape(text))
}

func percent(v float64) string {
	n := int(math.Round(v))
	if n >= 0 {
		return fmt.Sprintf("+%d%%", n)
	}
	return fmt.Sprintf("%d%%", n)
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func clampFloat(v, lo, hi, fallback float64) float64 {
	if v == 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return fallback
	}
	return math.Max(lo, math.Min(hi, v))
}
