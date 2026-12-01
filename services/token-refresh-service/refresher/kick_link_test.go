package refresher_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/caesar/all-chat/services/token-refresh-service/repository"
	authOAuth "github.com/caesar/all-chat/services/auth-service/oauth"
	"golang.org/x/oauth2"
)

type kickLinkCall struct {
	rowID        string
	storedToken  string
	refreshToken string
}

func (r *fakeRepo) GetExpiringKickLinkTokens(_ context.Context, _ time.Duration, _ int) ([]*repository.ExpiringToken, error) {
	return nil, nil
}
func (r *fakeRepo) UpdateKickLinkTokens(_ context.Context, rowID, stored string, token *oauth2.Token) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updatedKickLinks = append(r.updatedKickLinks, kickLinkCall{rowID: rowID, storedToken: stored, refreshToken: token.RefreshToken})
	return r.updateErr
}
func (r *fakeRepo) MarkKickLinkTokenPermanentlyFailed(_ context.Context, rowID, stored string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.markedKickLinks = append(r.markedKickLinks, kickLinkCall{rowID: rowID, storedToken: stored})
	return nil
}

func kickLinkToken() *repository.ExpiringToken {
	return &repository.ExpiringToken{
		ID:                 "42",
		Platform:           "kick",
		Username:           "j2milad",
		ChannelID:          "j2milad",
		TokenType:          "kick_link",
		RefreshToken:       "old-refresh",
		StoredRefreshToken: "enc:old-refresh",
		ExpiresAt:          time.Now().Add(10 * time.Minute),
	}
}

// A kick_oauth_tokens row is refreshed by row id and written back guarded by
// the refresh token as stored, so kick-listener never sees an expired token.
func TestRefreshPlatform_KickLinkToken_UpdatesRowByID(t *testing.T) {
	repo := &fakeRepo{}
	provider := &fakeProvider{
		platform: authOAuth.PlatformKick,
		token:    &oauth2.Token{AccessToken: "fresh", RefreshToken: "fresh-refresh", Expiry: time.Now().Add(2 * time.Hour)},
	}
	mgr := newTestManager(repo, map[authOAuth.Platform]authOAuth.OAuthProvider{authOAuth.PlatformKick: provider})

	mgr.ExposedRefreshPlatform(context.Background(), authOAuth.PlatformKick, []*repository.ExpiringToken{kickLinkToken()})

	if len(repo.updatedKickLinks) != 1 {
		t.Fatalf("expected 1 UpdateKickLinkTokens call, got %d", len(repo.updatedKickLinks))
	}
	got := repo.updatedKickLinks[0]
	if got.rowID != "42" || got.storedToken != "enc:old-refresh" || got.refreshToken != "fresh-refresh" {
		t.Errorf("unexpected update %+v", got)
	}
}

// Kick may answer a refresh without a new refresh token; the current one stays.
func TestRefreshPlatform_KickLinkToken_KeepsRefreshTokenWhenOmitted(t *testing.T) {
	repo := &fakeRepo{}
	provider := &fakeProvider{
		platform: authOAuth.PlatformKick,
		token:    &oauth2.Token{AccessToken: "fresh", Expiry: time.Now().Add(2 * time.Hour)},
	}
	mgr := newTestManager(repo, map[authOAuth.Platform]authOAuth.OAuthProvider{authOAuth.PlatformKick: provider})

	mgr.ExposedRefreshPlatform(context.Background(), authOAuth.PlatformKick, []*repository.ExpiringToken{kickLinkToken()})

	if len(repo.updatedKickLinks) != 1 || repo.updatedKickLinks[0].refreshToken != "old-refresh" {
		t.Fatalf("expected the old refresh token to be kept, got %+v", repo.updatedKickLinks)
	}
}

// A revoked Kick refresh token is cleared (guarded) instead of retried forever.
func TestRefreshPlatform_NonRetryableError_MarksKickLinkToken(t *testing.T) {
	repo := &fakeRepo{}
	provider := &fakeProvider{platform: authOAuth.PlatformKick, err: errors.New("invalid_grant: token has been revoked")}
	mgr := newTestManager(repo, map[authOAuth.Platform]authOAuth.OAuthProvider{authOAuth.PlatformKick: provider})

	mgr.ExposedRefreshPlatform(context.Background(), authOAuth.PlatformKick, []*repository.ExpiringToken{kickLinkToken()})

	if len(repo.markedKickLinks) != 1 || repo.markedKickLinks[0].rowID != "42" || repo.markedKickLinks[0].storedToken != "enc:old-refresh" {
		t.Fatalf("expected the Kick row to be marked, got %+v", repo.markedKickLinks)
	}
}
