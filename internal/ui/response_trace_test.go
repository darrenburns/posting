package ui

import (
	"strings"
	"testing"
	"time"

	t "github.com/darrenburns/terma"

	"github.com/darrenburns/posting/v3/internal/model"
)

// wireHop is a sent request whose header names and values are long enough to
// wrap, so the header columns and the timing bars are tested against the width.
func wireHop() model.WireHop {
	return model.WireHop{
		Index:      1,
		Kind:       model.WireHopInitial,
		Method:     model.MethodPost,
		URL:        "https://api.example.com/v1/organisations/acme/users?page=1&per_page=20&api_key=s3cr3t",
		Proto:      "HTTP/2.0",
		Authority:  "api.example.com",
		RemoteAddr: "203.0.113.10:443",
		TLS:        "TLS 1.3 · h2",
		ReusedConn: true,
		Headers: []model.WireHeader{
			{Name: "Accept", Value: "application/json", Source: model.HeaderSourceUser},
			{Name: "Authorization", Value: "Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0", Source: model.HeaderSourceAuth},
			{Name: "Content-Type", Value: "application/json", Source: model.HeaderSourceAuto},
			{Name: "Cookie", Value: "session=abc123; theme=dark", Source: model.HeaderSourceCookie},
			{Name: "User-Agent", Value: "posting/3.0.0-dev (darwin; arm64) a deliberately long product token list that has to wrap", Source: model.HeaderSourceAuto},
			{Name: "X-Extremely-Long-Custom-Request-Header-Name", Value: "short", Source: model.HeaderSourceUser},
			{Name: "X-Trace", Value: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},
		},
		Body: &model.WireBody{
			Type:        model.BodyRaw,
			ContentType: "application/json",
			Bytes:       34,
			Text:        `{"name":"Ada","admin":true}`,
		},
		StatusCode: 201,
		Reason:     "Created",
		Duration:   42 * time.Millisecond,
		Trace:      fixedResponse().Trace,
	}
}

func wireApp(tt *testing.T, hops ...model.WireHop) *App {
	tt.Helper()
	app := testApp()
	app.openRequest(sampleRequest(tt, "Create user"))
	s := app.current()
	resp := fixedResponse()
	resp.Wire = &model.WireExchange{Hops: hops}
	s.showResponse(resp, nil)
	s.phase.Set(exchangeDone)
	s.responseTab.Set("trace")
	return app
}

func TestSnapshotTraceHopDetail(tt *testing.T) {
	app := wireApp(tt, wireHop())
	app.layout.Set(layoutHorizontal)
	t.AssertSnapshotNamed(tt, "Trace_hop_wide", app, 170, snapH, "Sent request details: full-width timing bars and aligned header name, value and source columns")
	app = wireApp(tt, wireHop())
	app.layout.Set(layoutHorizontal)
	t.AssertSnapshotNamed(tt, "Trace_hop_narrow", app, 84, 44, "In a narrow pane the timing bars shrink, long header names and values wrap in their columns, and the hint bar is compact")
}

func TestSnapshotTraceHops(tt *testing.T) {
	first := wireHop()
	first.Method, first.Body = model.MethodGet, nil
	first.StatusCode, first.Reason, first.Location = 302, "Found", "https://api.example.com/v2/users"
	second := wireHop()
	second.Index, second.Kind, second.Method, second.Body = 2, model.WireHopRedirect, model.MethodGet, nil
	second.URL = "https://api.example.com/v2/users"
	second.StatusCode, second.Reason = 200, "OK"
	t.AssertSnapshotNamed(tt, "Trace_hops_split", wireApp(tt, first, second), 150, 48, "A redirect chain lists its hops beside the selected hop's details, which fit the split pane")
}

// The detail pane measures itself, so nothing in it may be clipped by the
// pane's right edge whatever the width.
func TestTraceHopDetailFitsItsWidth(tt *testing.T) {
	for _, width := range []int{84, 100, 130, 170, 220} {
		app := wireApp(tt, wireHop())
		app.layout.Set(layoutHorizontal)
		sc := newScreen(app, width, 110)
		screen := sc.renderer.ScreenText()
		for _, want := range []string{"24.00 ms", "42.00 ms", "Sent headers (7)", "X-Trace", "cookie", "89abcdef", "Reveal"} {
			if !strings.Contains(screen, want) {
				tt.Errorf("width %d: %q is not on screen\n%s", width, want, screen)
			}
		}
		// Secrets stay masked until revealed.
		if strings.Contains(screen, "eyJhbGci") || strings.Contains(screen, "s3cr3t") {
			tt.Errorf("width %d: secrets are shown unmasked\n%s", width, screen)
		}
		// Measuring settles: another frame at the same width changes nothing.
		got := app.current().traceState.detailWidth.Peek()
		if got <= 0 {
			tt.Fatalf("width %d: the detail pane was not measured", width)
		}
		sc.render()
		if again := app.current().traceState.detailWidth.Peek(); again != got || sc.renderer.ScreenText() != screen {
			tt.Errorf("width %d: layout did not settle (%d → %d)", width, got, again)
		}
	}
}

// History on disk has no wire details, so the ones for this session's sends
// are kept beside it and dropped with their entries.
func TestHistoryKeepsWireDetailsForTheSession(tt *testing.T) {
	stored := &memoryHistory{}
	app := New(Config{Collection: model.SampleCollection(), History: stored, UserHost: "user@host"})
	defer app.Close()
	updates := make(chan func(), 8)
	app.dispatch = func(fn func()) { updates <- fn }

	resp := fixedResponse()
	resp.Wire = &model.WireExchange{Hops: []model.WireHop{wireHop()}}
	app.appendHistory(sentEntry(0, sampleRequest(tt, "Create user"), resp, time.Now()))
	historyUpdate(tt, updates)
	entry := app.history.Peek()[0]
	if app.sessionWire[entry.ID] != resp.Wire {
		tt.Fatalf("wire details were not kept for entry %d: %v", entry.ID, app.sessionWire)
	}

	// Reopen the entry as it comes back from disk.
	saved := *entry.Response
	saved.Wire = nil
	entry.Response = &saved
	app.openHistory(entry)
	if got := app.current().wire.Peek(); got != resp.Wire {
		tt.Fatalf("history did not restore the wire details: %v", got)
	}

	app.deleteHistory([]model.HistoryEntry{entry})
	historyUpdate(tt, updates)
	if len(app.sessionWire) != 0 {
		tt.Fatalf("wire details outlived their entry: %v", app.sessionWire)
	}
}
