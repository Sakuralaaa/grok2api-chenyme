package account

import (
	"context"
	"errors"
	"strings"
	"time"

	accountdomain "github.com/chenyme/grok2api/backend/internal/domain/account"
	"github.com/chenyme/grok2api/backend/internal/infra/provider"
)

const (
	// ConsoleRiskRoutedBlockReason marks durable per-model blocks installed
	// when a Console account fails the zero-cost grok-4.7 search-tool probe
	// ("no tools were specified"). The same upstream risk routing also causes
	// linked Grok Web accounts to fail grok-chat-build and output unrelated
	// decoy images (farmers markets / landscapes) for Web image generation.
	ConsoleRiskRoutedBlockReason   = "console_risk_routed"
	consoleRiskRoutedBlockDuration = 24 * time.Hour
	consoleRiskProbeModel          = "grok-4.7"
	consoleRiskProbeTimeout        = 15 * time.Second
)

// webRiskRoutedBlockedModels lists every Grok Web upstream model affected by
// Console/Web shared account risk routing: grok-chat-build plus all Web image
// generation and editing routes. Normal text chat (fast/auto) remains enabled.
var webRiskRoutedBlockedModels = []string{
	"grok-chat-build",
	"grok-imagine-image",
	"grok-imagine-image-quality",
	"grok-imagine-image-2.0",
	"imagine-image-edit",
}

type modelQuotaBlockCleaner interface {
	DeleteModelQuotaBlocksByReason(ctx context.Context, accountID uint64, reason string) error
}

type modelQuotaBlockReader interface {
	GetActiveModelQuotaBlocks(ctx context.Context, accountIDs []uint64, now time.Time) (map[uint64][]accountdomain.ModelQuotaBlock, error)
}

// ApplyConsoleRiskRoutingBlocks durably blocks Console grok-4.7 (plus the
// triggering Console model if different) and propagates model-level blocks to
// every linked Grok Web account so it is excluded from Web image generation,
// Web image editing, and grok-chat-build scheduling without repeated retries.
func (s *Service) ApplyConsoleRiskRoutingBlocks(ctx context.Context, consoleAccountID uint64, triggeredModel string) ([]uint64, error) {
	if s == nil || s.accounts == nil || consoleAccountID == 0 {
		return nil, nil
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), credentialStateWriteTimeout)
	defer cancel()

	// Best-effort reconcile Console <-> Web links first so newly imported pairs
	// inherit the Web image/build shield immediately.
	s.reconcileProviderLinksBestEffort(writeCtx, consoleAccountID)

	now := s.now().UTC()
	until := now.Add(consoleRiskRoutedBlockDuration)

	consoleModels := []string{consoleRiskProbeModel}
	if model := strings.TrimSpace(triggeredModel); model != "" && !strings.EqualFold(model, consoleRiskProbeModel) {
		consoleModels = append(consoleModels, model)
	}

	var firstErr error
	for _, model := range consoleModels {
		if err := s.accounts.UpsertModelQuotaBlock(writeCtx, accountdomain.ModelQuotaBlock{
			AccountID:     consoleAccountID,
			UpstreamModel: model,
			Reason:        ConsoleRiskRoutedBlockReason,
			CooldownUntil: until,
			UpdatedAt:     now,
		}); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	var affectedWebIDs []uint64
	credential, getErr := s.accounts.Get(writeCtx, consoleAccountID)
	if getErr == nil {
		seenWeb := make(map[uint64]struct{}, len(credential.LinkedAccounts))
		for _, linked := range credential.LinkedAccounts {
			if linked.Provider != accountdomain.ProviderWeb || linked.ID == 0 {
				continue
			}
			if _, dup := seenWeb[linked.ID]; dup {
				continue
			}
			seenWeb[linked.ID] = struct{}{}
			affectedWebIDs = append(affectedWebIDs, linked.ID)
			for _, webModel := range webRiskRoutedBlockedModels {
				if err := s.accounts.UpsertModelQuotaBlock(writeCtx, accountdomain.ModelQuotaBlock{
					AccountID:     linked.ID,
					UpstreamModel: webModel,
					Reason:        ConsoleRiskRoutedBlockReason,
					CooldownUntil: until,
					UpdatedAt:     now,
				}); err != nil && firstErr == nil {
					firstErr = err
				}
			}
		}
	}

	if s.logger != nil {
		s.logger.Warn(
			"console_risk_routing_blocks_applied",
			"console_account_id", consoleAccountID,
			"console_models", consoleModels,
			"linked_web_account_ids", affectedWebIDs,
			"web_models", webRiskRoutedBlockedModels,
			"cooldown", consoleRiskRoutedBlockDuration.String(),
		)
	}
	return affectedWebIDs, firstErr
}

// ClearConsoleRiskRoutingBlocks removes previously persisted risk-routing
// blocks when a fresh zero-cost probe confirms the Console account is healthy.
func (s *Service) ClearConsoleRiskRoutingBlocks(ctx context.Context, consoleAccountID uint64) []uint64 {
	if s == nil || s.accounts == nil || consoleAccountID == 0 {
		return nil
	}
	cleaner, ok := s.accounts.(modelQuotaBlockCleaner)
	if !ok {
		return nil
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), credentialStateWriteTimeout)
	defer cancel()

	_ = cleaner.DeleteModelQuotaBlocksByReason(writeCtx, consoleAccountID, ConsoleRiskRoutedBlockReason)

	var affectedWebIDs []uint64
	credential, err := s.accounts.Get(writeCtx, consoleAccountID)
	if err == nil {
		seenWeb := make(map[uint64]struct{}, len(credential.LinkedAccounts))
		for _, linked := range credential.LinkedAccounts {
			if linked.Provider != accountdomain.ProviderWeb || linked.ID == 0 {
				continue
			}
			if _, dup := seenWeb[linked.ID]; dup {
				continue
			}
			seenWeb[linked.ID] = struct{}{}
			affectedWebIDs = append(affectedWebIDs, linked.ID)
			_ = cleaner.DeleteModelQuotaBlocksByReason(writeCtx, linked.ID, ConsoleRiskRoutedBlockReason)
		}
	}
	return affectedWebIDs
}

// applyWebOnlyRiskRoutingBlocks persists the Web-side build/image risk blocks
// for a standalone Web account that is not linked to a Console account.
func (s *Service) applyWebOnlyRiskRoutingBlocks(ctx context.Context, webAccountID uint64) error {
	if s == nil || s.accounts == nil || webAccountID == 0 {
		return nil
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), credentialStateWriteTimeout)
	defer cancel()
	now := s.now().UTC()
	until := now.Add(consoleRiskRoutedBlockDuration)
	var firstErr error
	for _, webModel := range webRiskRoutedBlockedModels {
		if err := s.accounts.UpsertModelQuotaBlock(writeCtx, accountdomain.ModelQuotaBlock{
			AccountID:     webAccountID,
			UpstreamModel: webModel,
			Reason:        ConsoleRiskRoutedBlockReason,
			CooldownUntil: until,
			UpdatedAt:     now,
		}); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.logger != nil {
		s.logger.Warn(
			"web_standalone_risk_routing_blocks_applied",
			"web_account_id", webAccountID,
			"web_models", webRiskRoutedBlockedModels,
			"cooldown", consoleRiskRoutedBlockDuration.String(),
		)
	}
	return firstErr
}

func (s *Service) clearWebOnlyRiskRoutingBlocks(ctx context.Context, webAccountID uint64) {
	if s == nil || s.accounts == nil || webAccountID == 0 {
		return
	}
	cleaner, ok := s.accounts.(modelQuotaBlockCleaner)
	if !ok {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), credentialStateWriteTimeout)
	defer cancel()
	_ = cleaner.DeleteModelQuotaBlocksByReason(writeCtx, webAccountID, ConsoleRiskRoutedBlockReason)
}

// ProbeConsoleRiskRoutedBestEffort runs the zero-cost Console grok-4.7 search
// tool probe during quota sync so risk-routed accounts are shielded before
// live requests hit them. Works for Console accounts, linked Web accounts, and
// standalone Web accounts (which share the exact same xAI SSO token).
func (s *Service) ProbeConsoleRiskRoutedBestEffort(ctx context.Context, accountID uint64) {
	if s == nil || s.accounts == nil || s.providers == nil || accountID == 0 || ctx.Err() != nil {
		return
	}
	prober, ok := s.providers.ConsoleRiskProbe(accountdomain.ProviderConsole)
	if !ok {
		return
	}
	credential, err := s.accounts.Get(ctx, accountID)
	if err != nil {
		return
	}

	var consoleTarget *accountdomain.Credential
	var standaloneWebID uint64
	switch credential.Provider {
	case accountdomain.ProviderConsole:
		targetCopy := credential
		consoleTarget = &targetCopy
	case accountdomain.ProviderWeb:
		var linkedConsoleID uint64
		for _, linked := range credential.LinkedAccounts {
			if linked.Provider == accountdomain.ProviderConsole && linked.ID != 0 {
				linkedConsoleID = linked.ID
				break
			}
		}
		if linkedConsoleID != 0 {
			if linkedCred, getErr := s.accounts.Get(ctx, linkedConsoleID); getErr == nil && linkedCred.Provider == accountdomain.ProviderConsole {
				consoleTarget = &linkedCred
			}
		}
		if consoleTarget == nil {
			// Standalone Web account (not linked to Console): probe directly
			// with its own SSO token using a synthetic Console credential view.
			standaloneWebID = credential.ID
			probeCopy := credential
			probeCopy.Provider = accountdomain.ProviderConsole
			consoleTarget = &probeCopy
		}
	default:
		return
	}

	if consoleTarget == nil || consoleTarget.AuthType != accountdomain.AuthTypeSSO || strings.TrimSpace(consoleTarget.EncryptedAccessToken) == "" {
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, consoleRiskProbeTimeout)
	defer cancel()
	result, probeErr := prober.ProbeConsoleRiskRouted(probeCtx, *consoleTarget)
	if probeErr != nil {
		if !errors.Is(probeErr, context.Canceled) && s.logger != nil {
			s.logger.Debug("console_risk_probe_inconclusive", "account_id", consoleTarget.ID, "error", probeErr)
		}
		return
	}
	switch result {
	case provider.ConsoleRiskProbeRouted:
		if standaloneWebID != 0 {
			if applyErr := s.applyWebOnlyRiskRoutingBlocks(ctx, standaloneWebID); applyErr != nil && s.logger != nil {
				s.logger.Warn("web_standalone_risk_routing_blocks_failed", "account_id", standaloneWebID, "error", applyErr)
			}
			return
		}
		if _, applyErr := s.ApplyConsoleRiskRoutingBlocks(ctx, consoleTarget.ID, consoleRiskProbeModel); applyErr != nil && s.logger != nil {
			s.logger.Warn("console_risk_routing_blocks_failed", "account_id", consoleTarget.ID, "error", applyErr)
		}
	case provider.ConsoleRiskProbeHealthy:
		if standaloneWebID != 0 {
			s.clearWebOnlyRiskRoutingBlocks(ctx, standaloneWebID)
			return
		}
		s.ClearConsoleRiskRoutingBlocks(ctx, consoleTarget.ID)
	}
}
