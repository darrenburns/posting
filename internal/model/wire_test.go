package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMaskWireHeader(t *testing.T) {
	cases := []struct {
		name      string
		header    string
		value     string
		want      string
		sensitive bool
	}{
		{
			name:      "bearer keeps scheme",
			header:    "Authorization",
			value:     "Bearer secret-jwt-token",
			want:      "Bearer ••••••••••",
			sensitive: true,
		},
		{
			name:      "basic keeps scheme",
			header:    "Authorization",
			value:     "Basic YWRhOnNlY3JldA==",
			want:      "Basic ••••••••••",
			sensitive: true,
		},
		{
			name:      "digest masks proof fields only",
			header:    "Authorization",
			value:     `Digest username="ada", realm="test", nonce="abc", uri="/secret", response="deadbeef", qop=auth, nc=00000001, cnonce="xyz"`,
			want:      `Digest username="ada", realm="test", nonce="••••••••••", uri="/secret", response="••••••••••", qop=auth, nc=00000001, cnonce="••••••••••"`,
			sensitive: true,
		},
		{
			name:      "cookie keeps names only",
			header:    "Cookie",
			value:     "session_id=abc123; theme=dark",
			want:      "session_id=••••••••••; theme=••••••••••",
			sensitive: true,
		},
		{
			name:      "hyphenated api key masked",
			header:    "X-API-Key",
			value:     "sk_live_12345",
			want:      "••••••••••",
			sensitive: true,
		},
		{
			name:      "regular header untouched",
			header:    "X-Request-ID",
			value:     "7f3c9a12-4b10",
			want:      "7f3c9a12-4b10",
			sensitive: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, sensitive := MaskWireHeader(tc.header, tc.value)
			if got != tc.want || sensitive != tc.sensitive {
				t.Fatalf("MaskWireHeader(%q, %q) = (%q, %v), want (%q, %v)", tc.header, tc.value, got, sensitive, tc.want, tc.sensitive)
			}
		})
	}
}

func TestMaskWireURL(t *testing.T) {
	got, sensitive := MaskWireURL("https://ada:hunter2@api.example.com/items?page=2&api_key=sk_123&token=secret-val")
	if !sensitive {
		t.Fatal("expected sensitive URL to be masked")
	}
	if strings.Contains(got, "hunter2") || strings.Contains(got, "sk_123") || strings.Contains(got, "secret-val") {
		t.Fatalf("secrets leaked in masked URL: %q", got)
	}
	if !strings.Contains(got, "page=2") || !strings.Contains(got, "api_key=••••••••••") || !strings.Contains(got, "token=••••••••••") {
		t.Fatalf("unexpected masked URL: %q", got)
	}

	plain, sensitive := MaskWireURL("https://api.example.com/items?page=2&sort=asc")
	if sensitive || plain != "https://api.example.com/items?page=2&sort=asc" {
		t.Fatalf("plain URL changed: (%q, %v)", plain, sensitive)
	}
}

func TestTruncateWireTextUTF8(t *testing.T) {
	text := "hello café world"
	got, truncated := TruncateWireText(text, 10)
	if !truncated {
		t.Fatal("expected truncation")
	}
	if got != "hello caf" {
		t.Fatalf("TruncateWireText = %q, want %q", got, "hello caf")
	}
}

func TestResponseWireExcludedFromJSON(t *testing.T) {
	resp := Response{
		StatusCode: 200,
		Reason:     "OK",
		Wire: &WireExchange{
			Hops: []WireHop{{
				Index: 1,
				URL:   "https://api.example.com/secret?api_key=top-secret",
				Headers: []WireHeader{{
					Name:   "Authorization",
					Value:  "Bearer super-secret-oauth-token",
					Source: HeaderSourceAuth,
				}},
			}},
		},
	}
	data, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(data), "super-secret-oauth-token") || strings.Contains(string(data), "top-secret") || strings.Contains(string(data), `"Wire"`) {
		t.Fatalf("wire data leaked into JSON: %s", data)
	}
}
