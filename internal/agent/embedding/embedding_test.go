package embedding

import (
	"context"
	"cybertown/internal/agent/config"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestEmbedPreservesStatusOnNonJSONErrorBody(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     make(http.Header),
			}, nil
		}),
	}
	e, err := NewEmbedder(config.EmbedderConfig{
		Model:     "doubao-embedding-vision",
		BaseURL:   "https://example.invalid/api/plan",
		APIKey:    "test-key",
		Dimension: 1024,
	}, client)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.EmbedMemory("hello", context.Background())
	if err == nil || !strings.Contains(err.Error(), "status=404") {
		t.Fatalf("expected status=404 error, got %v", err)
	}
}
