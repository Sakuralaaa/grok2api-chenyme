package gateway

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	accountapp "github.com/chenyme/grok2api/backend/internal/application/account"
	accountdomain "github.com/chenyme/grok2api/backend/internal/domain/account"
	"github.com/chenyme/grok2api/backend/internal/infra/persistence/relational"
	"github.com/chenyme/grok2api/backend/internal/infra/provider"
	"github.com/chenyme/grok2api/backend/internal/infra/runtime/memory"
)

func TestConsoleSearchToolsShieldDoesNotClobberTeamRateLimit(t *testing.T) {
	service := &Service{
		rateLimits:     make(map[string]teamModelRateLimit),
		rateLimitTeams: make(map[uint64]teamRateLimitObservation),
	}
	now := time.Now().UTC()
	credential := accountdomain.Credential{
		ID:       42,
		Provider: accountdomain.ProviderConsole,
		TeamID:   "team-real-uuid",
	}

	// 1. Account hits search-tool gating on grok-4.7
	service.markTeamModelRateLimit(credential, "grok-4.7", provider.RateLimitMetadata{
		Scope:      "search_tools",
		TeamID:     "console-search-tools:42",
		Model:      "grok-4.7",
		RetryAfter: 6 * time.Hour,
	}, now)

	// 2. Same account hits a real Team RPS 429 on grok-4.3 (matching credential.TeamID)
	service.markTeamModelRateLimit(credential, "grok-4.3", provider.RateLimitMetadata{
		Scope:      provider.RateLimitScopeRPS,
		TeamID:     "team-real-uuid",
		Model:      "grok-4.3",
		RetryAfter: time.Minute,
	}, now)

	// Both shields must remain active independently without clobbering each other.
	if _, ok := service.activeTeamModelRateLimit(credential, "grok-4.7", now.Add(time.Second)); !ok {
		t.Fatal("grok-4.7 search_tools shield was lost after real team rate limit")
	}
	if _, ok := service.activeTeamModelRateLimit(credential, "grok-4.3", now.Add(time.Second)); !ok {
		t.Fatal("grok-4.3 real team rate limit was lost")
	}
	if _, ok := service.activeTeamModelRateLimit(credential, "grok-4.6", now.Add(time.Second)); ok {
		t.Fatal("unrelated model grok-4.6 must not be shielded")
	}
}

func TestGatewayConsoleRiskRoutedBlocksSelectorAcrossConsoleAndLinkedWeb(t *testing.T) {
	ctx := context.Background()
	database, err := relational.OpenSQLite(ctx, filepath.Join(t.TempDir(), "gateway-console-risk.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.InitializeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	repo := relational.NewAccountRepository(database)
	sharedUserID := "22222222-2222-4222-8222-222222222222"
	consoleCred, _, err := repo.UpsertByIdentity(ctx, accountdomain.Credential{
		Provider: accountdomain.ProviderConsole, AuthType: accountdomain.AuthTypeSSO,
		Name: "console-1", UserID: sharedUserID,
		SourceKey:            "console-sso:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		EncryptedAccessToken: "encrypted-sso",
		Enabled:              true, AuthStatus: accountdomain.AuthStatusActive, MaxConcurrent: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	webCred, _, err := repo.UpsertByIdentity(ctx, accountdomain.Credential{
		Provider: accountdomain.ProviderWeb, AuthType: accountdomain.AuthTypeSSO,
		Name: "web-1", UserID: sharedUserID,
		SourceKey:            "sso:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		EncryptedAccessToken: "encrypted-sso",
		Enabled:              true, AuthStatus: accountdomain.AuthStatusActive, WebTier: accountdomain.WebTierBasic, MaxConcurrent: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.ReconcileProviderLinks(ctx, consoleCred.ID); err != nil {
		t.Fatal(err)
	}

	selector := NewSelector(repo, memory.NewConcurrencyLimiter(), memory.NewStickyStore(), nil, time.Hour, time.Second, time.Minute)
	accountSvc := accountapp.NewService(repo, nil, nil, nil, nil, nil, nil)
	service := &Service{
		accounts: accountSvc,
		selector: selector,
		logger:   slog.Default(),
	}

	// Prime selector caches before blocking to prove overlay invalidation works immediately.
	lease, err := selector.Acquire(ctx, accountdomain.ProviderWeb, 0, "grok-imagine-image", "", "", nil, false)
	if err != nil || lease.Credential.ID != webCred.ID {
		t.Fatalf("pre-block web imagine acquire = (%#v, %v)", lease, err)
	}
	lease.Release()

	// Trigger the Console 400 risk-routing linkage.
	service.applyConsoleRiskRoutingBlocks(ctx, "req-risk-1", consoleCred, "grok-4.7")

	// Console grok-4.7 must be rejected immediately by Selector (zero retries).
	if l, err := selector.Acquire(ctx, accountdomain.ProviderConsole, 0, "grok-4.7", "", "", nil, false); err == nil {
		l.Release()
		t.Fatal("Console grok-4.7 should be blocked in Selector")
	} else {
		var unavailable *SelectionUnavailableError
		if !errors.As(err, &unavailable) || unavailable.Reason != SelectionModelCooling {
			t.Fatalf("Console grok-4.7 err = %v, want SelectionModelCooling", err)
		}
	}

	// Console grok-4.3 must remain schedulable.
	if l, err := selector.Acquire(ctx, accountdomain.ProviderConsole, 0, "grok-4.3", "", "", nil, false); err != nil || l.Credential.ID != consoleCred.ID {
		t.Fatalf("Console grok-4.3 should remain schedulable: (%#v, %v)", l, err)
	} else {
		l.Release()
	}

	// Linked Web account must be rejected immediately for grok-chat-build and Web image models.
	for _, blockedWebModel := range []string{"grok-chat-build", "grok-imagine-image", "grok-imagine-image-quality", "grok-imagine-image-2.0", "imagine-image-edit"} {
		if l, err := selector.Acquire(ctx, accountdomain.ProviderWeb, 0, blockedWebModel, "", "", nil, false); err == nil {
			l.Release()
			t.Fatalf("linked Web model %q should be blocked in Selector", blockedWebModel)
		} else {
			var unavailable *SelectionUnavailableError
			if !errors.As(err, &unavailable) || unavailable.Reason != SelectionModelCooling {
				t.Fatalf("linked Web model %q err = %v, want SelectionModelCooling", blockedWebModel, err)
			}
		}
	}

	// Linked Web grok-chat-fast must remain schedulable.
	if l, err := selector.Acquire(ctx, accountdomain.ProviderWeb, 0, "grok-chat-fast", "", "", nil, false); err != nil || l.Credential.ID != webCred.ID {
		t.Fatalf("linked Web grok-chat-fast should remain schedulable: (%#v, %v)", l, err)
	} else {
		l.Release()
	}
}
