package account

import (
	"context"
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"

	accountdomain "github.com/chenyme/grok2api/backend/internal/domain/account"
	"github.com/chenyme/grok2api/backend/internal/infra/persistence/relational"
	"github.com/chenyme/grok2api/backend/internal/infra/provider"
	webprovider "github.com/chenyme/grok2api/backend/internal/infra/provider/web"
	"github.com/chenyme/grok2api/backend/internal/infra/security"
	"github.com/chenyme/grok2api/backend/internal/repository"
)

func TestSyncConsoleAccountsToWebCreatesLinksAndSkipsExistingOnMissing(t *testing.T) {
	ctx := context.Background()
	database, err := relational.OpenSQLite(ctx, filepath.Join(t.TempDir(), "console-to-web.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.InitializeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	repo := relational.NewAccountRepository(database)
	cipher, err := security.NewCipher(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	webAdapter := webprovider.NewAdapter(webprovider.Config{}, nil, cipher, nil, nil)
	service := NewService(repo, nil, nil, nil, provider.NewRegistry(webAdapter), cipher, nil)

	tokenA := "sso-token-alpha-1234567890"
	tokenB := "sso-token-beta-9876543210"
	encA, _ := cipher.Encrypt(tokenA)
	encB, _ := cipher.Encrypt(tokenB)
	cfCookie, _ := cipher.Encrypt("cf_clearance=abc")

	consoleA, _, err := repo.UpsertByIdentity(ctx, accountdomain.Credential{
		Provider:                  accountdomain.ProviderConsole,
		AuthType:                  accountdomain.AuthTypeSSO,
		Name:                      "Grok Console Alpha",
		SourceKey:                 "console-sso:" + security.HashToken(tokenA),
		EncryptedAccessToken:      encA,
		EncryptedCloudflareCookie: cfCookie,
		Enabled:                   true,
		AuthStatus:                accountdomain.AuthStatusActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	consoleB, _, err := repo.UpsertByIdentity(ctx, accountdomain.Credential{
		Provider:             accountdomain.ProviderConsole,
		AuthType:             accountdomain.AuthTypeSSO,
		Name:                 "Custom Console Name",
		SourceKey:            "console-sso:" + security.HashToken(tokenB),
		EncryptedAccessToken: encB,
		Enabled:              true,
		AuthStatus:           accountdomain.AuthStatusActive,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Sync only consoleA -> creates Web account with matching SSO & friendly name
	var observed []uint64
	first, err := service.SyncConsoleAccountsToWebWithStrategy(ctx, []uint64{consoleA.ID}, WebConsoleSyncMissing, func(accountID uint64) error {
		observed = append(observed, accountID)
		return nil
	}, nil)
	if err != nil {
		t.Fatalf("first sync err = %v", err)
	}
	if first.Created != 1 || first.Updated != 0 || first.Skipped != 0 || len(observed) != 1 {
		t.Fatalf("first result = %#v observed=%v", first, observed)
	}
	webA, err := repo.Get(ctx, observed[0])
	if err != nil {
		t.Fatal(err)
	}
	if webA.Provider != accountdomain.ProviderWeb || webA.Name != "Grok Web Alpha" {
		t.Fatalf("webA = %#v", webA)
	}
	gotToken, err := cipher.Decrypt(webA.EncryptedAccessToken)
	if err != nil || gotToken != tokenA {
		t.Fatalf("webA token = %q err=%v", gotToken, err)
	}
	gotCF, err := cipher.Decrypt(webA.EncryptedCloudflareCookie)
	if err != nil || gotCF != "cf_clearance=abc" {
		t.Fatalf("webA cf cookie = %q err=%v", gotCF, err)
	}
	if !hasLinkedProvider(webA, accountdomain.ProviderConsole) {
		t.Fatalf("webA missing Console link: %#v", webA.LinkedAccounts)
	}

	// 2. Sync ALL with strategy=missing -> skips consoleA, creates webB for consoleB
	second, err := service.SyncAllConsoleAccountsToWebWithStrategy(ctx, WebConsoleSyncMissing, nil, nil)
	if err != nil {
		t.Fatalf("second sync err = %v", err)
	}
	if second.Created != 1 || second.Skipped != 1 {
		t.Fatalf("second result = %#v, want created=1 skipped=1", second)
	}
	if len(second.AccountIDs) != 1 {
		t.Fatalf("second accountIDs = %v", second.AccountIDs)
	}
	webB, err := repo.Get(ctx, second.AccountIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	if webB.Name != "Custom Console Name" || !strings.HasPrefix(webB.SourceKey, "sso:") {
		t.Fatalf("webB = %#v", webB)
	}

	// 3. Re-sync ALL with strategy=all -> updates both existing Web accounts idempotently
	third, err := service.SyncAllConsoleAccountsToWebWithStrategy(ctx, WebConsoleSyncAll, nil, nil)
	if err != nil {
		t.Fatalf("third sync err = %v", err)
	}
	if third.Created != 0 || third.Updated != 2 || third.Skipped != 0 {
		t.Fatalf("third result = %#v, want created=0 updated=2 skipped=0", third)
	}
	webAccounts, total, err := repo.List(ctx, repository.AccountListQuery{
		Page:   repository.PageQuery{Limit: 10},
		Filter: repository.AccountListFilter{Provider: string(accountdomain.ProviderWeb)},
	})
	if err != nil || total != 2 || len(webAccounts) != 2 {
		t.Fatalf("web accounts total=%d len=%d err=%v", total, len(webAccounts), err)
	}
	_ = consoleB
}
