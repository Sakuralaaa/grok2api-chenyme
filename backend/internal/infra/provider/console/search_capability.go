package console

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chenyme/grok2api/backend/internal/domain/account"
	egressdomain "github.com/chenyme/grok2api/backend/internal/domain/egress"
	infraegress "github.com/chenyme/grok2api/backend/internal/infra/egress"
	"github.com/chenyme/grok2api/backend/internal/infra/provider"
	"golang.org/x/sync/singleflight"
)

// Live 2026-10-29: some Console teams have the server-side search tools gated
// off for grok-4.5 and newer (grok-4.3 still works on the same team). Upstream
// then silently drops web_search/x_search: with client function tools the model
// answers from memory, and without them the request fails with
// "A tool_choice was set on the request but no tools were specified.".
//
// Live 2026-11-27: the exact same account-level risk routing also causes linked
// Grok Web accounts to fail grok-chat-build and silently return unrelated decoy
// images (farmers markets / landscapes) for Web image generation.
//
// Capability is learned with a free probe: a tool_choice naming a function that
// is not declared makes a capable team answer "Required function ... is not
// present in the provided tools" and a risk-routed one answer "no tools were
// specified". Both are 400s that are never billed.

const (
	consoleRiskProbeModel            = "grok-4.7"
	consoleRiskProbeTimeout          = 15 * time.Second
	consoleSearchProbeFunction       = "grok2api_search_probe"
	consoleSearchCapabilityTTL       = 6 * time.Hour
	consoleSearchUnavailableTTL      = 6 * time.Hour
	consoleSearchCapabilityCacheSize = 8192
	consoleSearchUnavailableCode     = "console_search_tools_unavailable"
	// RateLimitScopeSearchTools marks the synthetic team+model shield used when
	// the account's team cannot use the built-in search tools for a model.
	consoleRateLimitScopeSearchTools = "search_tools"
)

// consoleSearchProbeEnabled lets the package tests that count upstream
// requests keep their exact request sequence; production always probes.
var consoleSearchProbeEnabled = true

type consoleSearchCapability struct {
	capable   bool
	expiresAt time.Time
}

type consoleSearchCapabilityCache struct {
	mu      sync.Mutex
	entries map[string]consoleSearchCapability
	probes  singleflight.Group
}

func newConsoleSearchCapabilityCache() *consoleSearchCapabilityCache {
	return &consoleSearchCapabilityCache{entries: make(map[string]consoleSearchCapability)}
}

func consoleSearchCapabilityKey(accountID uint64, model string) string {
	return strconv.FormatUint(accountID, 10) + "|" + strings.ToLower(strings.TrimSpace(model))
}

func (c *consoleSearchCapabilityCache) get(accountID uint64, model string, now time.Time) (bool, bool) {
	if c == nil {
		return false, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	key := consoleSearchCapabilityKey(accountID, model)
	entry, ok := c.entries[key]
	if !ok {
		return false, false
	}
	if !now.Before(entry.expiresAt) {
		delete(c.entries, key)
		return false, false
	}
	return entry.capable, true
}

func (c *consoleSearchCapabilityCache) set(accountID uint64, model string, capable bool, now time.Time) {
	if c == nil {
		return
	}
	ttl := consoleSearchCapabilityTTL
	if !capable {
		ttl = consoleSearchUnavailableTTL
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= consoleSearchCapabilityCacheSize {
		for existingKey, existing := range c.entries {
			if !now.Before(existing.expiresAt) {
				delete(c.entries, existingKey)
			}
		}
		if len(c.entries) >= consoleSearchCapabilityCacheSize {
			var oldestKey string
			var oldestAt time.Time
			for existingKey, existing := range c.entries {
				if oldestKey == "" || existing.expiresAt.Before(oldestAt) {
					oldestKey = existingKey
					oldestAt = existing.expiresAt
				}
			}
			if oldestKey != "" {
				delete(c.entries, oldestKey)
			}
		}
	}
	c.entries[consoleSearchCapabilityKey(accountID, model)] = consoleSearchCapability{capable: capable, expiresAt: now.Add(ttl)}
}

// consoleBodyHasSearchTools reports whether the outbound Responses body asks for
// web_search or x_search with a tool_choice that lets the model use them.
func consoleBodyHasSearchTools(body []byte) bool {
	var payload struct {
		Tools      []map[string]any `json:"tools"`
		ToolChoice any              `json:"tool_choice"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return false
	}
	if choice, ok := payload.ToolChoice.(string); ok && strings.EqualFold(strings.TrimSpace(choice), "none") {
		return false
	}
	for _, tool := range payload.Tools {
		if typeName, _ := tool["type"].(string); typeName == "web_search" || typeName == "x_search" {
			return true
		}
	}
	return false
}

// isConsoleSearchToolsDroppedBody matches the upstream rejection a gated team
// returns when every declared tool was a server-side search tool.
func isConsoleSearchToolsDroppedBody(body []byte) bool {
	return strings.Contains(strings.ToLower(string(body)), "tool_choice was set on the request but no tools were specified")
}

// consoleSearchCapable returns false only when the account's team is known to
// have the search tools gated off for the model. Unknown outcomes (network
// errors, other statuses) return true so a probe problem never blocks traffic.
func (a *Adapter) consoleSearchCapable(ctx context.Context, credential account.Credential, ssoToken string, lease *infraegress.Lease, upstreamModel string) bool {
	if a.searchCaps == nil || !consoleSearchProbeEnabled {
		return true
	}
	result, _ := a.probeConsoleSearchCapability(ctx, credential, ssoToken, lease, upstreamModel)
	return result != provider.ConsoleRiskProbeRouted
}

// ProbeConsoleRiskRouted runs the zero-cost grok-4.7 search-tool probe on a
// Console account so sync/quota refresh paths can detect risk-routed accounts
// upfront and shield both Console grok-4.7 and linked Web media/build routes.
func (a *Adapter) ProbeConsoleRiskRouted(ctx context.Context, credential account.Credential) (provider.ConsoleRiskProbeResult, error) {
	if a == nil || a.searchCaps == nil || credential.Provider != account.ProviderConsole {
		return provider.ConsoleRiskProbeInconclusive, nil
	}
	now := time.Now()
	if capable, ok := a.searchCaps.get(credential.ID, consoleRiskProbeModel, now); ok {
		if capable {
			return provider.ConsoleRiskProbeHealthy, nil
		}
		return provider.ConsoleRiskProbeRouted, nil
	}
	token, err := a.cipher.Decrypt(credential.EncryptedAccessToken)
	if err != nil {
		return provider.ConsoleRiskProbeInconclusive, err
	}
	if strings.TrimSpace(token) == "" {
		return provider.ConsoleRiskProbeInconclusive, provider.ErrUnauthorized
	}
	probeCtx, cancel := context.WithTimeout(ctx, consoleRiskProbeTimeout)
	defer cancel()
	lease, err := a.egress.AcquireCredential(probeCtx, egressdomain.ScopeConsole, credential)
	if err != nil {
		return provider.ConsoleRiskProbeInconclusive, err
	}
	defer lease.Release()
	return a.probeConsoleSearchCapability(probeCtx, credential, token, lease, consoleRiskProbeModel)
}

func (a *Adapter) probeConsoleSearchCapability(ctx context.Context, credential account.Credential, ssoToken string, lease *infraegress.Lease, upstreamModel string) (provider.ConsoleRiskProbeResult, error) {
	now := time.Now()
	if capable, ok := a.searchCaps.get(credential.ID, upstreamModel, now); ok {
		if capable {
			return provider.ConsoleRiskProbeHealthy, nil
		}
		return provider.ConsoleRiskProbeRouted, nil
	}
	key := consoleSearchCapabilityKey(credential.ID, upstreamModel)
	value, err, _ := a.searchCaps.probes.Do(key, func() (any, error) {
		probeNow := time.Now()
		if capable, ok := a.searchCaps.get(credential.ID, upstreamModel, probeNow); ok {
			if capable {
				return provider.ConsoleRiskProbeHealthy, nil
			}
			return provider.ConsoleRiskProbeRouted, nil
		}
		probe, _ := json.Marshal(map[string]any{
			"model":             upstreamModel,
			"input":             "ping",
			"tools":             []any{map[string]any{"type": "web_search"}},
			"tool_choice":       map[string]any{"type": "function", "name": consoleSearchProbeFunction},
			"max_output_tokens": 16,
			"store":             false,
		})
		response, reqErr := a.doDPoPRequest(ctx, credential, ssoToken, lease, http.MethodPost, consoleEndpoint(a.config().BaseURL), probe, "*/*")
		if reqErr != nil {
			return provider.ConsoleRiskProbeInconclusive, reqErr
		}
		data, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		_ = response.Body.Close()
		if response.StatusCode == http.StatusForbidden && shouldInvalidateConsoleClearance(data) {
			lease.InvalidateClearance()
		}
		text := strings.ToLower(string(data))
		switch {
		case response.StatusCode == http.StatusBadRequest && isConsoleSearchToolsDroppedBody(data):
			a.searchCaps.set(credential.ID, upstreamModel, false, probeNow)
			a.logger().Warn("console_search_tools_unavailable", "account_id", credential.ID, "model", upstreamModel)
			return provider.ConsoleRiskProbeRouted, nil
		case response.StatusCode == http.StatusBadRequest && strings.Contains(text, consoleSearchProbeFunction) && strings.Contains(text, "not present"):
			a.searchCaps.set(credential.ID, upstreamModel, true, probeNow)
			return provider.ConsoleRiskProbeHealthy, nil
		case response.StatusCode >= 200 && response.StatusCode < 300:
			a.searchCaps.set(credential.ID, upstreamModel, true, probeNow)
			return provider.ConsoleRiskProbeHealthy, nil
		default:
			return provider.ConsoleRiskProbeInconclusive, nil
		}
	})
	result, ok := value.(provider.ConsoleRiskProbeResult)
	if !ok {
		return provider.ConsoleRiskProbeInconclusive, err
	}
	return result, err
}

var _ provider.ConsoleRiskProbeAdapter = (*Adapter)(nil)

// consoleSearchUnavailableResponse is a synthetic team+model 429 so the gateway
// rotates to another account without penalising this one for other models.
func consoleSearchUnavailableResponse(credential account.Credential, upstreamModel string) *provider.Response {
	retryAfter := consoleSearchUnavailableTTL
	response := jsonProviderResponse(http.StatusTooManyRequests, map[string]any{"error": map[string]any{
		"type":    "rate_limit_error",
		"code":    consoleSearchUnavailableCode,
		"message": "该 Console 账号的 " + upstreamModel + " 暂不支持 web_search/x_search，已切换其他账号",
	}})
	response.Header.Set("Retry-After", strconv.FormatInt(int64(retryAfter/time.Second), 10))
	response.RateLimit = &provider.RateLimitMetadata{
		Scope:      consoleRateLimitScopeSearchTools,
		TeamID:     "console-search-tools:" + strconv.FormatUint(credential.ID, 10),
		Model:      upstreamModel,
		RetryAfter: retryAfter,
	}
	return response
}
