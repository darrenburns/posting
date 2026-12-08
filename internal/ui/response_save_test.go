package ui

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	t "github.com/darrenburns/terma"

	"github.com/darrenburns/posting/v3/internal/model"
)

func TestSaveResponseBodyAvailableForAnyResponse(tt *testing.T) {
	app := testApp()
	hasSave := func() bool {
		return slices.ContainsFunc(app.paletteItems(), func(item t.CommandPaletteItem) bool {
			return item.Label == "Save response body…"
		})
	}
	if hasSave() {
		tt.Fatal("Save response body… should not appear without a response")
	}

	raw := []byte(`{"id":1,"name":"Ada"}`)
	resp := &model.Response{
		StatusCode: 200,
		Reason:     "OK",
		URL:        "https://api.example.com/users",
		Headers:    []model.Header{{Name: "Content-Type", Value: "application/json; charset=utf-8"}},
		Body:       raw,
	}
	app.current().showResponse(resp, nil)
	app.current().phase.Set(exchangeDone)

	if !hasSave() {
		tt.Fatal("Save response body… should appear for non-image responses")
	}

	app.openResponseSave(resp)
	if got := app.responseSave.path.GetText(); got != "users.json" {
		tt.Fatalf("suggested filename = %q, want %q", got, "users.json")
	}
	dest := filepath.Join(tt.TempDir(), "out.json")
	app.responseSave.path.SetText(dest)
	app.submitResponseSave()
	data, err := os.ReadFile(dest)
	if err != nil {
		tt.Fatalf("read saved file: %v", err)
	}
	if !bytes.Equal(data, raw) {
		tt.Fatalf("saved bytes = %q, want original raw bytes %q", data, raw)
	}

	// Extension guessing handles +json and common types without overriding an existing extension.
	for _, tc := range []struct {
		url, ct, want string
	}{
		{"https://api.example.com/errors", "application/problem+json", "errors.json"},
		{"https://api.example.com/export", "text/csv", "export.csv"},
		{"https://api.example.com/report.bin", "application/json", "report.bin"},
	} {
		r := &model.Response{URL: tc.url, Headers: []model.Header{{Name: "Content-Type", Value: tc.ct}}}
		app.openResponseSave(r)
		if got := app.responseSave.path.GetText(); got != tc.want {
			tt.Fatalf("openResponseSave(%q, %q) = %q, want %q", tc.url, tc.ct, got, tc.want)
		}
	}
}

func TestSmartJSONDetectionInTextResponseView(tt *testing.T) {
	wantIndented := "{\n  \"a\": 1,\n  \"b\": [\n    2\n  ]\n}"
	for _, tc := range []struct {
		name     string
		ct       string
		body     string
		prettify bool
		wantBody string
		wantLang string
	}{
		{
			name:     "text/plain object prettified and highlighted",
			ct:       "text/plain",
			body:     `{"a":1,"b":[2]}`,
			prettify: true,
			wantBody: wantIndented,
			wantLang: "json",
		},
		{
			name:     "missing content-type array prettified and highlighted",
			ct:       "",
			body:     "  [1,2]  ",
			prettify: true,
			wantBody: "[\n  1,\n  2\n]",
			wantLang: "json",
		},
		{
			name:     "prettify disabled keeps raw text but still highlights JSON",
			ct:       "text/plain",
			body:     `{"a":1,"b":[2]}`,
			prettify: false,
			wantBody: `{"a":1,"b":[2]}`,
			wantLang: "json",
		},
		{
			name:     "non-json bracket prefix untouched",
			ct:       "text/plain",
			body:     "[INFO] started",
			prettify: true,
			wantBody: "[INFO] started",
			wantLang: "",
		},
		{
			name:     "scalar text/plain not treated as json container",
			ct:       "text/plain",
			body:     "42",
			prettify: true,
			wantBody: "42",
			wantLang: "",
		},
		{
			name:     "explicit yaml keeps yaml lexer",
			ct:       "text/yaml",
			body:     `{"a":1}`,
			prettify: true,
			wantBody: `{"a":1}`,
			wantLang: "yaml",
		},
	} {
		tt.Run(tc.name, func(tt *testing.T) {
			resp := &model.Response{Body: []byte(tc.body), BodyContentType: tc.ct}
			if got := formatBody(resp, tc.prettify); got != tc.wantBody {
				tt.Fatalf("formatBody = %q, want %q", got, tc.wantBody)
			}
			state, _ := t.NewJSONViewerState(resp.Body)
			if got := responseLanguage(resp.ContentType(), resp.Body, state != nil); got != tc.wantLang {
				tt.Fatalf("responseLanguage = %q, want %q", got, tc.wantLang)
			}
		})
	}
}
