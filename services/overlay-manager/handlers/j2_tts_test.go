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

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/caesar/all-chat/services/overlay-manager/models"
	"github.com/caesar/all-chat/services/overlay-manager/repository"
	ttspkg "github.com/caesar/all-chat/services/overlay-manager/tts"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type mockAzureStore struct {
	mu      sync.Mutex
	keys    map[string]*models.AzureTTSKey
	secrets map[string][]byte
}

func newMockAzureStore() *mockAzureStore {
	return &mockAzureStore{keys: map[string]*models.AzureTTSKey{}, secrets: map[string][]byte{}}
}

func (m *mockAzureStore) GetAzureKey(_ context.Context, userID string) (*models.AzureTTSKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.keys[userID]
	if !ok {
		return nil, repository.ErrAzureTTSNotFound
	}
	c := *k
	return &c, nil
}

func (m *mockAzureStore) UpsertAzureKey(_ context.Context, userID string, enc []byte, region, voice string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.keys[userID]
	if enc == nil {
		if !ok {
			return repository.ErrAzureTTSNotFound
		}
		k.Region, k.Voice = region, voice
		return nil
	}
	m.keys[userID] = &models.AzureTTSKey{UserID: userID, EncryptedKey: enc, Region: region, Voice: voice}
	return nil
}

func (m *mockAzureStore) DeleteAzureKey(_ context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.keys, userID)
	return nil
}

func (m *mockAzureStore) GetOverlaySecret(_ context.Context, overlayID string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.secrets[overlayID], nil
}

func (m *mockAzureStore) EnsureOverlaySecret(_ context.Context, overlayID string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.secrets[overlayID]; ok {
		return s, nil
	}
	m.secrets[overlayID] = bytes.Repeat([]byte{0x33}, 32)
	return m.secrets[overlayID], nil
}

func (m *mockAzureStore) RotateOverlaySecret(_ context.Context, overlayID string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.secrets[overlayID] = bytes.Repeat([]byte{0x44}, 32)
	return m.secrets[overlayID], nil
}

// lookupOverlays owns overlay "ov-1" for user "user-1".
type lookupOverlays struct{}

func (lookupOverlays) GetByID(_ context.Context, id string) (*models.Overlay, error) {
	if id != "ov-1" {
		return nil, errors.New("not found")
	}
	return &models.Overlay{ID: id, UserID: "user-1"}, nil
}

func (l lookupOverlays) GetByIDAndUserID(ctx context.Context, id, userID string) (*models.Overlay, error) {
	if userID != "user-1" {
		return nil, errors.New("not found")
	}
	return l.GetByID(ctx, id)
}

type azureFixture struct {
	store    *mockAzureStore
	handler  *J2TTSHandler
	router   *gin.Engine
	synths   atomic.Int32
	lastSSML atomic.Value
}

// newAzureFixture serves a fake Azure Speech region ("westeurope") that
// accepts the key "good-key".
func newAzureFixture(t *testing.T, withRedis bool) *azureFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	f := &azureFixture{store: newMockAzureStore()}
	azure := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Ocp-Apim-Subscription-Key") != "good-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/cognitiveservices/voices/list":
			_, _ = w.Write([]byte(`[{"ShortName":"fa-IR-FaridNeural","DisplayName":"Farid","Locale":"fa-IR","LocaleName":"Persian (Iran)","Gender":"Male"}]`))
		case "/cognitiveservices/v1":
			f.synths.Add(1)
			b, _ := io.ReadAll(r.Body)
			f.lastSSML.Store(string(b))
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("MP3DATA"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(azure.Close)

	tts := NewTTSHandler(&mockTTSRepo{}, &mockOverlays{owned: true}, testCipher(t), "https://allch.at", zap.NewNop())
	var rdb redis.Cmdable
	if withRedis {
		mr := miniredis.RunT(t)
		rdb = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	}
	f.handler = NewJ2TTSHandler(tts, f.store, lookupOverlays{}, rdb)
	f.handler.azureBaseURL = func(region string) string {
		if region != "westeurope" {
			return "http://127.0.0.1:1"
		}
		return azure.URL
	}

	r := gin.New()
	auth := func(c *gin.Context) { c.Set("user_id", "user-1"); c.Next() }
	r.GET("/:id/azure-tts", auth, f.handler.HandleGetAzure)
	r.PUT("/:id/azure-tts", auth, f.handler.HandleSaveAzure)
	r.DELETE("/:id/azure-tts", auth, f.handler.HandleDeleteAzure)
	r.POST("/:id/azure-tts/voices", auth, f.handler.HandleAzureVoices)
	r.POST("/:id/tts/speak-owner", auth, f.handler.HandleSpeakOwner)
	r.POST("/:id/tts/speak", f.handler.HandleSpeakToken)
	f.router = r
	return f
}

func (f *azureFixture) do(method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	return w
}

func (f *azureFixture) save(t *testing.T) {
	t.Helper()
	w := f.do(http.MethodPut, "/ov-1/azure-tts", `{"key":"good-key","region":"westeurope","voice":"fa-IR-FaridNeural"}`, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestAzureSaveEncryptsKeyAndHidesIt(t *testing.T) {
	f := newAzureFixture(t, false)
	f.save(t)

	stored := f.store.keys["user-1"]
	require.NotNil(t, stored)
	assert.NotContains(t, string(stored.EncryptedKey), "good-key")

	w := f.do(http.MethodGet, "/ov-1/azure-tts", "", nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "good-key")
	var body map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, true, body["configured"])
	assert.Equal(t, "fa-IR-FaridNeural", body["voice"])
	assert.Contains(t, body["obs_url"], "/overlay/ov-1?tts_token=")
}

func TestAzureSaveRejectsBadKeyWith422(t *testing.T) {
	f := newAzureFixture(t, false)
	w := f.do(http.MethodPut, "/ov-1/azure-tts", `{"key":"bad","region":"westeurope","voice":"fa-IR-FaridNeural"}`, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	assert.Empty(t, f.store.keys)
}

func TestAzureSaveVoiceOnlyKeepsKey(t *testing.T) {
	f := newAzureFixture(t, false)
	w := f.do(http.MethodPut, "/ov-1/azure-tts", `{"region":"westeurope","voice":"fa-IR-DilaraNeural"}`, nil)
	assert.Equal(t, http.StatusBadRequest, w.Code, "no key saved yet")

	f.save(t)
	before := string(f.store.keys["user-1"].EncryptedKey)
	w = f.do(http.MethodPut, "/ov-1/azure-tts", `{"region":"westeurope","voice":"fa-IR-DilaraNeural"}`, nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, before, string(f.store.keys["user-1"].EncryptedKey))
	assert.Equal(t, "fa-IR-DilaraNeural", f.store.keys["user-1"].Voice)
}

func TestAzureSaveValidatesRegionAndVoice(t *testing.T) {
	f := newAzureFixture(t, false)
	w := f.do(http.MethodPut, "/ov-1/azure-tts", `{"key":"good-key","region":"west europe","voice":"fa-IR-FaridNeural"}`, nil)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w = f.do(http.MethodPut, "/ov-1/azure-tts", `{"key":"good-key","region":"westeurope","voice":"x\"><script>"}`, nil)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestAzureVoicesWithSavedKey(t *testing.T) {
	f := newAzureFixture(t, false)
	f.save(t)
	w := f.do(http.MethodPost, "/ov-1/azure-tts/voices", `{}`, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"name":"fa-IR-FaridNeural"`)
}

func TestSpeakOwnerAzureReturnsAudioAndEscapesSSML(t *testing.T) {
	f := newAzureFixture(t, false)
	f.save(t)
	w := f.do(http.MethodPost, "/ov-1/tts/speak-owner", `{"text":"سلام <b>&","provider":"azure","rate":1.5,"pitch":1}`, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "audio/mpeg", w.Header().Get("Content-Type"))
	assert.Equal(t, "MP3DATA", w.Body.String())
	ssml := f.lastSSML.Load().(string)
	assert.Contains(t, ssml, `xml:lang="fa-IR"`)
	assert.Contains(t, ssml, `<voice name="fa-IR-FaridNeural">`)
	assert.Contains(t, ssml, `rate="+50%"`)
	assert.Contains(t, ssml, `سلام &lt;b&gt;&amp;`)
}

func TestSpeakAzureNotConfiguredIs409(t *testing.T) {
	f := newAzureFixture(t, false)
	w := f.do(http.MethodPost, "/ov-1/tts/speak-owner", `{"text":"hi","provider":"azure"}`, nil)
	assert.Equal(t, http.StatusConflict, w.Code)
}

func TestSpeakTokenRequiresValidOverlayToken(t *testing.T) {
	f := newAzureFixture(t, false)
	f.save(t)
	w := f.do(http.MethodPost, "/ov-1/tts/speak", `{"text":"hi","provider":"azure"}`, nil)
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	secret, _ := f.store.EnsureOverlaySecret(context.Background(), "ov-1")
	token, err := ttspkg.SignOverlayToken("ov-1", secret)
	require.NoError(t, err)
	w = f.do(http.MethodPost, "/ov-1/tts/speak", `{"text":"hi","provider":"azure"}`,
		map[string]string{"Authorization": "Bearer " + token})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	other, _ := ttspkg.SignOverlayToken("ov-1", bytes.Repeat([]byte{0x99}, 32))
	w = f.do(http.MethodPost, "/ov-1/tts/speak", `{"text":"hi","provider":"azure"}`,
		map[string]string{"Authorization": "Bearer " + other})
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// TestSpeakSharesOneSynthesis is the reason the speak endpoint exists: the
// OBS overlay and the monitor view asking for the same message at the same
// time cost one Azure request.
func TestSpeakSharesOneSynthesis(t *testing.T) {
	f := newAzureFixture(t, true)
	f.save(t)
	secret, _ := f.store.EnsureOverlaySecret(context.Background(), "ov-1")
	token, _ := ttspkg.SignOverlayToken("ov-1", secret)

	body := `{"text":"یک پیام","provider":"azure","rate":1,"pitch":1}`
	var wg sync.WaitGroup
	codes := make([]int, 4)
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				codes[i] = f.do(http.MethodPost, "/ov-1/tts/speak-owner", body, nil).Code
			} else {
				codes[i] = f.do(http.MethodPost, "/ov-1/tts/speak", body,
					map[string]string{"Authorization": "Bearer " + token}).Code
			}
		}(i)
	}
	wg.Wait()
	for _, c := range codes {
		assert.Equal(t, http.StatusOK, c)
	}
	assert.Equal(t, int32(1), f.synths.Load())

	// A different message is a new synthesis.
	f.do(http.MethodPost, "/ov-1/tts/speak-owner", `{"text":"پیام دیگر","provider":"azure"}`, nil)
	assert.Equal(t, int32(2), f.synths.Load())
}

func TestAzureSSMLPercentages(t *testing.T) {
	s := azureSSML("en-US-AvaNeural", "hi", 0.5, 0.6)
	assert.Contains(t, s, `xml:lang="en-US"`)
	assert.Contains(t, s, `rate="-50%"`)
	assert.Contains(t, s, `pitch="-20%"`)
}
