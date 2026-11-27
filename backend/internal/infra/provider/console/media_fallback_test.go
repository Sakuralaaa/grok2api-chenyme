package console

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenyme/grok2api/backend/internal/infra/provider"
)

func TestIsConsoleImageSpendingLimitResponse(t *testing.T) {
	body := []byte(`{"code":"personal-team-blocked:spending-limit","error":"You have run out of credits"}`)
	result := &provider.Response{StatusCode: http.StatusPaymentRequired, Body: io.NopCloser(bytes.NewReader(body))}
	if !isConsoleImageSpendingLimitResponse(result) {
		t.Fatal("expected spending-limit 402 to be detected")
	}
	rest, _ := io.ReadAll(result.Body)
	if !bytes.Equal(rest, body) {
		t.Fatalf("body must be restored, got %q", rest)
	}
	other := &provider.Response{StatusCode: http.StatusPaymentRequired, Body: io.NopCloser(strings.NewReader(`{"code":"other"}`))}
	if isConsoleImageSpendingLimitResponse(other) {
		t.Fatal("other 402 codes must not trigger retry")
	}
	if isConsoleImageSpendingLimitResponse(&provider.Response{StatusCode: http.StatusTooManyRequests, Body: io.NopCloser(bytes.NewReader(body))}) {
		t.Fatal("only 402 triggers retry")
	}
}

func TestBuildConsoleImageToolPayload(t *testing.T) {
	payload := buildConsoleImageToolPayload(consoleImageToolModel, consoleImageFallback{prompt: "a cat", aspectRatio: "16:9", count: 2})
	text, _ := payload["input"].(string)
	for _, want := range []string{"image generation tool", "aspect ratio 16:9", "Generate 2 different images", "Prompt: a cat"} {
		if !strings.Contains(text, want) {
			t.Fatalf("prompt %q missing %q", text, want)
		}
	}
	if payload["tool_choice"] != "required" {
		t.Fatal("tool_choice must be required")
	}
	edit := buildConsoleImageToolPayload(consoleImageToolModel, consoleImageFallback{prompt: "make it red", count: 1, inputImages: []string{"data:image/png;base64,AAAA"}})
	raw, _ := json.Marshal(edit["input"])
	if !strings.Contains(string(raw), `"input_image"`) || !strings.Contains(string(raw), "edit the attached image") {
		t.Fatalf("edit input wrong: %s", raw)
	}
}

func TestParseConsoleImageToolOutput(t *testing.T) {
	data := []byte(`{"output":[{"type":"reasoning"},{"type":"image_generation_call","status":"completed","result":"QUJD"},{"type":"message"}]}`)
	images, err := parseConsoleImageToolOutput(data)
	if err != nil || len(images) != 1 || images[0] != "QUJD" {
		t.Fatalf("unexpected %v %v", images, err)
	}
	if _, err := parseConsoleImageToolOutput([]byte(`{"output":[{"type":"message"}]}`)); err == nil {
		t.Fatal("expected error when no image")
	}
}

func TestParseConsoleToolBase64Image(t *testing.T) {
	raw, mime := parseConsoleToolBase64Image("data:image/png;base64,iVBORw0KGgoAAA==")
	if raw != "iVBORw0KGgoAAA==" || mime != "image/png" {
		t.Fatalf("got raw=%q mime=%q", raw, mime)
	}
	raw, mime = parseConsoleToolBase64Image("UklGRh4AAABXRUJQ")
	if raw != "UklGRh4AAABXRUJQ" || mime != "image/webp" {
		t.Fatalf("got raw=%q mime=%q", raw, mime)
	}
	raw, mime = parseConsoleToolBase64Image("/9j/4AAQSkZJRg==")
	if raw != "/9j/4AAQSkZJRg==" || mime != "image/jpeg" {
		t.Fatalf("got raw=%q mime=%q", raw, mime)
	}
}

func TestConsoleImageFallbackSkipsGatedToolPlanAndPreservesRetryAfter(t *testing.T) {
	oldDelays := consoleImageRetryDelays
	consoleImageRetryDelays = [...]time.Duration{0, 0, 0, 0}
	t.Cleanup(func() { consoleImageRetryDelays = oldDelays })

	var stdCalls, toolCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/dpop/token" {
			serveTestDPoPToken(t, w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/images/generations" {
			stdCalls.Add(1)
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = io.WriteString(w, `{"code":"personal-team-blocked:spending-limit","error":"out of credits"}`)
			return
		}
		if r.URL.Path == "/v1/responses" {
			n := toolCalls.Add(1)
			if n == 1 {
				// First plan returns gated-tool 400 -> must continue to plan 2
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"code":"invalid-argument","error":"A tool_choice was set on the request but no tools were specified."}`)
				return
			}
			// Second plan returns 429 with Retry-After -> must preserve header
			w.Header().Set("Retry-After", "42")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":"rate limited"}`)
			return
		}
	}))
	defer server.Close()

	adapter, credential := newConsoleTestAdapter(t, server.URL)
	resp, err := adapter.GenerateImage(context.Background(), provider.ImageGenerationRequest{
		Credential: credential, Model: "grok-imagine-image-2.0", Prompt: "a cat", Count: 1, ResponseFormat: "b64_json",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if stdCalls.Load() != consoleImageSpendingLimitAttempts || toolCalls.Load() != 2 {
		t.Fatalf("stdCalls=%d toolCalls=%d", stdCalls.Load(), toolCalls.Load())
	}
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "42" {
		t.Fatalf("status=%d retryAfter=%q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
}
