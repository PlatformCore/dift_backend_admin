package signedurl_test

import (
	"testing"
	"time"

	"github.com/yourorg/storage-media-service/internal/config"
	"github.com/yourorg/storage-media-service/internal/signedurl"
	"github.com/yourorg/storage-media-service/internal/storage/memory"
)

func newEngine() *signedurl.Engine {
	return signedurl.NewEngine(memory.New(), config.AuthConfig{
		SignedURLSecret:     "test-secret-key-32-bytes-long!!!",
		SignedURLDefaultTTL: time.Hour,
		SignedURLMaxTTL:     7 * 24 * time.Hour,
	})
}

func TestGenerateAndVerifyAppSignedURL(t *testing.T) {
	e := newEngine()

	rawURL, err := e.GenerateAppSignedURL("https://example.com/files/download", signedurl_test.SignedURLRequest{
		StorageKey: "uploads/2024/01/photo.jpg",
		Operation:  "get",
		ExpiresIn:  time.Hour,
	})
	if err != nil {
		t.Fatalf("GenerateAppSignedURL: %v", err)
	}
	if rawURL == "" {
		t.Fatal("expected non-empty URL")
	}

	// Parse the query string from the URL
	idx := 0
	for i, c := range rawURL {
		if c == '?' {
			idx = i + 1
			break
		}
	}
	query := rawURL[idx:]

	claims, err := e.VerifyAppSignedURL(query)
	if err != nil {
		t.Fatalf("VerifyAppSignedURL: %v", err)
	}
	if claims.StorageKey != "uploads/2024/01/photo.jpg" {
		t.Fatalf("expected storage key mismatch: got %q", claims.StorageKey)
	}
	if claims.Operation != "get" {
		t.Fatalf("expected operation 'get', got %q", claims.Operation)
	}
}

func TestVerifyTamperedSignature(t *testing.T) {
	e := newEngine()

	rawURL, _ := e.GenerateAppSignedURL("https://example.com/dl", signedurl_test.SignedURLRequest{
		StorageKey: "file.txt",
		Operation:  "get",
		ExpiresIn:  time.Hour,
	})

	// Tamper with sig
	idx := 0
	for i, c := range rawURL {
		if c == '?' {
			idx = i + 1
			break
		}
	}
	query := rawURL[idx:] + "&tampered=true"
	// replace sig param value
	query = query[:len(query)-20] + "XXXXXXXXXXXXXXXXXXXXXXX"

	_, err := e.VerifyAppSignedURL(query)
	if err == nil {
		t.Fatal("expected error for tampered signature")
	}
}

func TestParseDurationString(t *testing.T) {
	cases := []struct {
		input    string
		expected time.Duration
		wantErr  bool
	}{
		{"1h", time.Hour, false},
		{"30m", 30 * time.Minute, false},
		{"7d", 7 * 24 * time.Hour, false},
		{"invalid", 0, true},
	}

	for _, tc := range cases {
		d, err := signedurl.ParseDurationString(tc.input)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("input %q: expected error, got nil", tc.input)
			}
			continue
		}
		if err != nil {
			t.Fatalf("input %q: unexpected error: %v", tc.input, err)
		}
		if d != tc.expected {
			t.Fatalf("input %q: got %v, want %v", tc.input, d, tc.expected)
		}
	}
}
