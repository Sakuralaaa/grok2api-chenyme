package account

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	accountdomain "github.com/chenyme/grok2api/backend/internal/domain/account"
	"github.com/chenyme/grok2api/backend/internal/infra/provider"
)

type consoleWebSyncRepository interface {
	ListMissingWebSyncAccounts(ctx context.Context, ids []uint64) ([]accountdomain.Credential, error)
	ListMissingWebSyncBatch(ctx context.Context, afterID uint64, limit int) ([]accountdomain.Credential, int64, int64, error)
}

// SyncConsoleAccountsToWebWithProgress 使用 Console 账号的同一份 SSO 创建或更新 Web 账号。
func (s *Service) SyncConsoleAccountsToWebWithProgress(ctx context.Context, ids []uint64, observer ImportedAccountObserver, progress BatchProgressObserver) (ImportResult, error) {
	return s.SyncConsoleAccountsToWebWithStrategy(ctx, ids, WebConsoleSyncAll, observer, progress)
}

func (s *Service) SyncConsoleAccountsToWebWithStrategy(ctx context.Context, ids []uint64, strategy WebConsoleSyncStrategy, observer ImportedAccountObserver, progress BatchProgressObserver) (ImportResult, error) {
	if strategy != WebConsoleSyncAll && strategy != WebConsoleSyncMissing {
		return ImportResult{}, invalidInput("Grok Console 到 Web 同步策略无效")
	}
	ids, err := normalizeIDs(ids, maxWebConsoleSyncAccounts)
	if err != nil {
		return ImportResult{}, err
	}
	if strategy == WebConsoleSyncMissing {
		if repo, ok := s.accounts.(consoleWebSyncRepository); ok {
			values, err := repo.ListMissingWebSyncAccounts(ctx, ids)
			if err != nil {
				return ImportResult{}, mapRepositoryError(err)
			}
			result, err := s.syncConsoleCredentialsToWeb(ctx, values, observer, progress)
			result.Skipped = len(ids) - len(values)
			return result, err
		}
	}
	values := make([]accountdomain.Credential, 0, len(ids))
	for _, id := range ids {
		value, getErr := s.accounts.Get(ctx, id)
		if getErr != nil {
			return ImportResult{}, mapRepositoryError(getErr)
		}
		if strategy == WebConsoleSyncMissing && hasLinkedProvider(value, accountdomain.ProviderWeb) {
			continue
		}
		values = append(values, value)
	}
	result, err := s.syncConsoleCredentialsToWeb(ctx, values, observer, progress)
	if strategy == WebConsoleSyncMissing {
		result.Skipped = len(ids) - len(values)
	}
	return result, err
}

// SyncAllConsoleAccountsToWebWithStrategy 同步完整 Console 号池到 Web，避免前端分页遗漏账号。
func (s *Service) SyncAllConsoleAccountsToWebWithStrategy(ctx context.Context, strategy WebConsoleSyncStrategy, observer ImportedAccountObserver, progress BatchProgressObserver) (ImportResult, error) {
	if strategy != WebConsoleSyncAll && strategy != WebConsoleSyncMissing {
		return ImportResult{}, invalidInput("Grok Console 到 Web 同步策略无效")
	}
	batchSize := accountTaskBatchSize
	result := ImportResult{AccountIDs: make([]uint64, 0)}
	var afterID uint64
	completed := 0
	total := 0
	initialized := false
	missingRepo, hasMissingRepo := s.accounts.(consoleWebSyncRepository)
	for {
		var (
			values  []accountdomain.Credential
			count   int64
			skipped int64
			err     error
		)
		if strategy == WebConsoleSyncMissing && hasMissingRepo {
			values, count, skipped, err = missingRepo.ListMissingWebSyncBatch(ctx, afterID, batchSize)
		} else {
			values, count, err = s.accounts.ListProviderAccountBatch(ctx, accountdomain.ProviderConsole, afterID, batchSize)
		}
		if err != nil {
			return result, err
		}
		if !initialized {
			total = int(count)
			result.Skipped = int(skipped)
			initialized = true
			if progress != nil {
				if err := progress(0, total); err != nil {
					return result, err
				}
			}
		}
		if len(values) == 0 {
			return result, nil
		}
		batchValues := values
		if strategy == WebConsoleSyncMissing && !hasMissingRepo {
			filtered := make([]accountdomain.Credential, 0, len(values))
			for _, v := range values {
				if hasLinkedProvider(v, accountdomain.ProviderWeb) {
					result.Skipped++
					continue
				}
				filtered = append(filtered, v)
			}
			batchValues = filtered
		}
		if len(batchValues) > 0 {
			current, err := s.syncConsoleCredentialsToWeb(ctx, batchValues, observer, offsetBatchProgress(progress, completed, total))
			result.Created += current.Created
			result.Updated += current.Updated
			result.AccountIDs = append(result.AccountIDs, current.AccountIDs...)
			if err != nil {
				return result, err
			}
		}
		completed += len(values)
		afterID = values[len(values)-1].ID
		if len(values) < batchSize {
			return result, nil
		}
	}
}

func (s *Service) syncConsoleCredentialsToWeb(ctx context.Context, values []accountdomain.Credential, observer ImportedAccountObserver, progress BatchProgressObserver) (ImportResult, error) {
	adapter, ok := s.providers.CredentialCodec(accountdomain.ProviderWeb)
	if !ok {
		return ImportResult{}, fmt.Errorf("Grok Web Provider 未注册")
	}
	seeds := make([]provider.CredentialSeed, 0, len(values))
	for _, value := range values {
		if value.Provider != accountdomain.ProviderConsole || value.AuthType != accountdomain.AuthTypeSSO {
			return ImportResult{}, fmt.Errorf("%w: 仅 Grok Console SSO 账号支持同步到 Web", ErrUnsupported)
		}
		token, err := s.cipher.Decrypt(value.EncryptedAccessToken)
		if err != nil {
			return ImportResult{}, fmt.Errorf("解密 Grok Console SSO: %w", err)
		}
		if !utf8.ValidString(token) {
			return ImportResult{}, fmt.Errorf("解密 Grok Console SSO: 凭据不是合法 UTF-8")
		}
		payload, err := json.Marshal(map[string]string{"sso_token": token})
		if err != nil {
			return ImportResult{}, fmt.Errorf("生成 Grok Web SSO 凭据: %w", err)
		}
		parsed, err := adapter.ParseImportedCredentials(payload)
		if err != nil {
			return ImportResult{}, fmt.Errorf("生成 Grok Web SSO 凭据: %w", err)
		}
		if len(parsed) != 1 {
			return ImportResult{}, fmt.Errorf("生成 Grok Web SSO 凭据: 预期 1 个账号，实际 %d 个", len(parsed))
		}
		seed := parsed[0]
		seed.Provider = accountdomain.ProviderWeb
		seed.AuthType = accountdomain.AuthTypeSSO
		seed.Name = consoleWebAccountName(value.Name, seed.Name)
		if strings.TrimSpace(value.EncryptedCloudflareCookie) != "" {
			cookies, decryptErr := s.cipher.Decrypt(value.EncryptedCloudflareCookie)
			if decryptErr != nil {
				return ImportResult{}, fmt.Errorf("解密 Grok Console Cloudflare Cookie: %w", decryptErr)
			}
			seed.CloudflareCookies = cookies
		}
		seeds = append(seeds, seed)
	}
	return s.persistImportedSeeds(ctx, seeds, observer, progress)
}

func consoleWebAccountName(consoleName, fallback string) string {
	name := strings.TrimSpace(consoleName)
	if name == "" {
		return fallback
	}
	if suffix, ok := strings.CutPrefix(name, "Grok Console "); ok {
		return "Grok Web " + suffix
	}
	return name
}

func hasLinkedProvider(value accountdomain.Credential, target accountdomain.Provider) bool {
	for _, linked := range value.LinkedAccounts {
		if linked.Provider == target && linked.ID != 0 {
			return true
		}
	}
	return value.LinkedProvider == target && value.LinkedAccountID != 0
}
