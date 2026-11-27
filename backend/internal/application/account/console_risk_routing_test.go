package account

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	accountdomain "github.com/chenyme/grok2api/backend/internal/domain/account"
	"github.com/chenyme/grok2api/backend/internal/infra/persistence/relational"
	"github.com/chenyme/grok2api/backend/internal/infra/provider"
)

type stubConsoleRiskProbeAdapter struct {
	providerType accountdomain.Provider
	result       atomic.Int32
	probeCalls   atomic.Int32
}

func (a *stubConsoleRiskProbeAdapter) Provider() accountdomain.Provider { return a.providerType }
func (a *stubConsoleRiskProbeAdapter) Definition() provider.Definition {
	if a.providerType == accountdomain.ProviderConsole {
		return provider.Definition{Provider: accountdomain.ProviderConsole, Quota: provider.QuotaRemoteWindow}
	}
	return provider.Definition{Provider: accountdomain.ProviderWeb, Quota: provider.QuotaRemoteWindow}
}
func (a *stubConsoleRiskProbeAdapter) SyncQuota(_ context.Context, credential accountdomain.Credential) (provider.QuotaSnapshot, error) {
	now := time.Now().UTC()
	if a.providerType == accountdomain.ProviderConsole {
		return provider.QuotaSnapshot{
			SyncedAt: now,
			Windows: []accountdomain.QuotaWindow{
				{AccountID: credential.ID, Mode: "console", Remaining: 100, Total: 100, Source: accountdomain.QuotaSourceUpstream, UpdatedAt: now},
			},
		}, nil
	}
	return provider.QuotaSnapshot{
		Tier:     accountdomain.WebTierBasic,
		SyncedAt: now,
		Windows: []accountdomain.QuotaWindow{
			{AccountID: credential.ID, Mode: "fast", Remaining: 30, Total: 30, Source: accountdomain.QuotaSourceUpstream, UpdatedAt: now},
		},
	}, nil
}
func (a *stubConsoleRiskProbeAdapter) SyncQuotaMode(ctx context.Context, credential accountdomain.Credential, mode string) (accountdomain.QuotaWindow, error) {
	snap, err := a.SyncQuota(ctx, credential)
	if err != nil {
		return accountdomain.QuotaWindow{}, err
	}
	return snap.Windows[0], nil
}
func (a *stubConsoleRiskProbeAdapter) ProbeConsoleRiskRouted(_ context.Context, _ accountdomain.Credential) (provider.ConsoleRiskProbeResult, error) {
	a.probeCalls.Add(1)
	return provider.ConsoleRiskProbeResult(a.result.Load()), nil
}

func setupConsoleRiskTestDB(t *testing.T) (*relational.AccountRepository, accountdomain.Credential, accountdomain.Credential) {
	t.Helper()
	ctx := context.Background()
	database, err := relational.OpenSQLite(ctx, filepath.Join(t.TempDir(), "console-risk.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.InitializeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	repo := relational.NewAccountRepository(database)
	sharedUserID := "11111111-1111-4111-8111-111111111111"
	consoleCred, _, err := repo.UpsertByIdentity(ctx, accountdomain.Credential{
		Provider:             accountdomain.ProviderConsole,
		AuthType:             accountdomain.AuthTypeSSO,
		Name:                 "console-risk",
		UserID:               sharedUserID,
		SourceKey:            "console-sso:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		EncryptedAccessToken: "encrypted-sso",
		Enabled:              true,
		AuthStatus:           accountdomain.AuthStatusActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	webCred, _, err := repo.UpsertByIdentity(ctx, accountdomain.Credential{
		Provider:             accountdomain.ProviderWeb,
		AuthType:             accountdomain.AuthTypeSSO,
		Name:                 "web-risk",
		UserID:               sharedUserID,
		SourceKey:            "sso:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		EncryptedAccessToken: "encrypted-sso",
		Enabled:              true,
		AuthStatus:           accountdomain.AuthStatusActive,
		WebTier:              accountdomain.WebTierBasic,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.ReconcileProviderLinks(ctx, consoleCred.ID); err != nil {
		t.Fatal(err)
	}
	return repo, consoleCred, webCred
}

func hasActiveRiskBlock(t *testing.T, repo *relational.AccountRepository, p accountdomain.Provider, accountID uint64, model string) bool {
	t.Helper()
	candidates, err := repo.ListRoutingCandidates(context.Background(), p, 0, model, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range candidates {
		if c.Credential.ID == accountID {
			return c.ModelQuotaBlock != nil && c.ModelQuotaBlock.Reason == ConsoleRiskRoutedBlockReason && c.ModelQuotaBlock.CooldownUntil.After(time.Now().UTC())
		}
	}
	return false
}

func TestConsoleRiskProbeBlocksConsoleGrok47AndLinkedWebMediaAndBuild(t *testing.T) {
	ctx := context.Background()
	repo, consoleCred, webCred := setupConsoleRiskTestDB(t)

	consoleAdapter := &stubConsoleRiskProbeAdapter{providerType: accountdomain.ProviderConsole}
	consoleAdapter.result.Store(int32(provider.ConsoleRiskProbeRouted))
	webAdapter := &stubConsoleRiskProbeAdapter{providerType: accountdomain.ProviderWeb}
	service := NewService(repo, nil, nil, nil, provider.NewRegistry(consoleAdapter, webAdapter), nil, nil)

	if _, err := service.RefreshQuota(ctx, consoleCred.ID); err != nil {
		t.Fatalf("RefreshQuota err = %v", err)
	}
	if consoleAdapter.probeCalls.Load() != 1 {
		t.Fatalf("probeCalls = %d, want 1", consoleAdapter.probeCalls.Load())
	}

	// Console grok-4.7 must be blocked; Console grok-4.3 must remain usable.
	if !hasActiveRiskBlock(t, repo, accountdomain.ProviderConsole, consoleCred.ID, "grok-4.7") {
		t.Fatal("Console grok-4.7 was not blocked after risk probe")
	}
	if hasActiveRiskBlock(t, repo, accountdomain.ProviderConsole, consoleCred.ID, "grok-4.3") {
		t.Fatal("Console grok-4.3 must not be blocked by grok-4.7 risk probe")
	}

	// Linked Web account must be blocked for grok-chat-build and all Web image routes,
	// while grok-chat-fast and grok-chat-auto remain unaffected.
	for _, webModel := range webRiskRoutedBlockedModels {
		if !hasActiveRiskBlock(t, repo, accountdomain.ProviderWeb, webCred.ID, webModel) {
			t.Fatalf("linked Web model %q was not blocked", webModel)
		}
	}
	for _, unaffected := range []string{"grok-chat-fast", "grok-chat-auto"} {
		if hasActiveRiskBlock(t, repo, accountdomain.ProviderWeb, webCred.ID, unaffected) {
			t.Fatalf("linked Web model %q must remain unblocked", unaffected)
		}
	}

	// Add an unrelated model block and verify a healthy re-probe clears only console_risk_routed.
	if err := repo.UpsertModelQuotaBlock(ctx, accountdomain.ModelQuotaBlock{
		AccountID: consoleCred.ID, UpstreamModel: "grok-4.3", Reason: "model_quota_depleted",
		CooldownUntil: time.Now().UTC().Add(time.Hour), UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	consoleAdapter.result.Store(int32(provider.ConsoleRiskProbeHealthy))
	if _, err := service.RefreshQuota(ctx, consoleCred.ID); err != nil {
		t.Fatalf("second RefreshQuota err = %v", err)
	}
	if hasActiveRiskBlock(t, repo, accountdomain.ProviderConsole, consoleCred.ID, "grok-4.7") {
		t.Fatal("Console grok-4.7 risk block was not cleared after healthy probe")
	}
	for _, webModel := range webRiskRoutedBlockedModels {
		if hasActiveRiskBlock(t, repo, accountdomain.ProviderWeb, webCred.ID, webModel) {
			t.Fatalf("linked Web model %q risk block was not cleared after healthy probe", webModel)
		}
	}
	candidates, err := repo.ListRoutingCandidates(ctx, accountdomain.ProviderConsole, 0, "grok-4.3", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].ModelQuotaBlock == nil || candidates[0].ModelQuotaBlock.Reason != "model_quota_depleted" {
		t.Fatalf("unrelated model_quota_depleted block was cleared: %#v", candidates)
	}
}

func TestWebRefreshQuotaInheritsLinkedConsoleRiskBlocks(t *testing.T) {
	ctx := context.Background()
	repo, consoleCred, webCred := setupConsoleRiskTestDB(t)

	consoleAdapter := &stubConsoleRiskProbeAdapter{providerType: accountdomain.ProviderConsole}
	consoleAdapter.result.Store(int32(provider.ConsoleRiskProbeRouted))
	webAdapter := &stubConsoleRiskProbeAdapter{providerType: accountdomain.ProviderWeb}
	service := NewService(repo, nil, nil, nil, provider.NewRegistry(consoleAdapter, webAdapter), nil, nil)

	// Refreshing the Web account should probe its linked Console account and apply blocks to both.
	if _, err := service.RefreshQuota(ctx, webCred.ID); err != nil {
		t.Fatalf("Web RefreshQuota err = %v", err)
	}
	if !hasActiveRiskBlock(t, repo, accountdomain.ProviderConsole, consoleCred.ID, "grok-4.7") {
		t.Fatal("linked Console grok-4.7 was not blocked during Web RefreshQuota")
	}
	for _, webModel := range webRiskRoutedBlockedModels {
		if !hasActiveRiskBlock(t, repo, accountdomain.ProviderWeb, webCred.ID, webModel) {
			t.Fatalf("Web model %q was not blocked during Web RefreshQuota", webModel)
		}
	}
}
