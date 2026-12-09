package ui

import (
	"fmt"
	"strings"
	"testing"

	t "github.com/darrenburns/terma"

	"github.com/darrenburns/posting/v3/internal/model"
)

func TestTabStripClearsOverflowMarkAfterWidening(tt *testing.T) {
	app := testApp()
	app.openRequest(sampleRequest(tt, "List users"))
	s := app.current()
	resp := fixedResponse()
	resp.Body = []byte(strings.Repeat(`{"a":1}`, 2500))
	s.showResponse(resp, nil)
	s.phase.Set(exchangeDone)

	p := t.NewPilot(tt, app, 150, 44)
	app.toggleExpand("response")
	p.Advance(0)
	// Shrink to 105x30: frame 1 fits "Response" title and squeezes the tab strip,
	// frame 2 drops "Response" so the tab strip widens and all tabs fit.
	p.Resize(105, 30)
	if strings.Contains(p.ScreenText(), "›") {
		tt.Fatalf("stale › overflow mark lingered after resize to 105x30:\n%s", p.ScreenText())
	}
}

func TestBodyLineIndexMatchesCursorPosition(tt *testing.T) {
	var idx bodyLineIndex
	graphemes := []string{"a", "日", "\n", "\n", "本", "b", "\n", "c"}
	if got := idx.lineCount(graphemes); got != 4 {
		tt.Fatalf("lineCount = %d, want 4", got)
	}
	for c := 0; c <= len(graphemes)+1; c++ {
		want := cursorPosition(graphemes, c)
		got := idx.cursorPos(graphemes, c)
		if got != want {
			tt.Errorf("cursor=%d: got %q, want %q", c, got, want)
		}
	}
	// Empty document
	if got := idx.lineCount(nil); got != 1 {
		tt.Fatalf("empty lineCount = %d, want 1", got)
	}
	if got := idx.cursorPos(nil, 0); got != "1:1" {
		tt.Fatalf("empty cursorPos = %q, want 1:1", got)
	}
}

func TestResponseBodyHighlighterDoesNotMutateBaseAndOverlaysBracketAndVisual(tt *testing.T) {
	app := testApp()
	s := app.current()
	s.responseBody.SetText("[1]")
	s.responseBody.CursorIndex.Set(0)
	s.responseBody.SelectionAnchor.Set(0)
	s.responseVisual.Set(true)

	// Base slice with spare capacity to detect accidental backing-array mutation.
	backing := make([]t.TextHighlight, 1, 4)
	backing[0] = t.TextHighlight{Start: 0, End: 1, Style: t.SpanStyle{Foreground: t.Cyan}}
	sentinel := t.TextHighlight{Start: 99, End: 100}
	backing[:4][1] = sentinel
	base := t.HighlighterFunc(func(string, []string) []t.TextHighlight { return backing })

	hl := s.responseBodyHighlighter(base, true, t.Magenta)
	out := hl.Highlight("[1]", []string{"[", "1", "]"})
	if len(out) < 4 {
		tt.Fatalf("expected base + 2 bracket + 1 visual highlight, got %d", len(out))
	}
	if backing[:4][1] != sentinel {
		tt.Fatalf("overlay mutated base slice backing array: got %+v", backing[:4][1])
	}
	// Bracket at index 0 should preserve base Foreground while adding Bold, Underline, and Visual Background.
	last := out[len(out)-1]
	if last.Start != 0 || last.End != 1 || !last.Style.Bold || last.Style.Underline != t.UnderlineSingle || last.Style.Foreground != t.Cyan || last.Style.Background != t.Magenta {
		tt.Fatalf("unexpected combined highlight at index 0: %+v", last)
	}
}

func buildJapaneseJSONResponse(objects int) *model.Response {
	var sb strings.Builder
	sb.WriteString("[")
	for i := 0; i < objects; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		fmt.Fprintf(&sb, `{"id":%d,"name":"日本語アイテム%d","desc":"テスト用の日本語文字列です。これは折り返しを確認するための少し長めの日本語の文章です。"}`, i, i)
	}
	sb.WriteString("]")
	resp := fixedResponse()
	resp.Headers = []model.Header{{Name: "Content-Type", Value: "application/json"}}
	resp.Body = []byte(sb.String())
	return resp
}

func BenchmarkLargeJapaneseResponseScrollAndResize(b *testing.B) {
	resp := buildJapaneseJSONResponse(12000) // ~60k pretty-printed JSON lines
	app := testApp()
	req := model.Request{Name: "JP 60k", Method: model.MethodGet, URL: "https://example.com/jp-60k"}
	app.openRequest(req)
	s := app.current()
	entry := historyEntry(1, req, resp, model.StatusOf(req, resp))
	s.showResponse(resp, &entry)
	s.phase.Set(exchangeDone)
	s.responseBody.WrapMode.Set(t.WrapSoft)

	p := t.NewPilot(b, app, 130, 36)
	bounds, ok := p.Bounds("resp-body")
	if !ok {
		b.Fatal("resp-body bounds missing")
	}
	cx, cy := bounds.X+5, bounds.Y+2
	p.ClickAt(cx, cy)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p.Scroll(cx, cy, 1)
	}
}
