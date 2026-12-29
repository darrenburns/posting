package ui

import (
	"math"
	"strings"
	"testing"
	"time"

	t "github.com/darrenburns/terma"

	"github.com/darrenburns/posting/v3/internal/config"
	"github.com/darrenburns/posting/v3/internal/model"
)

func settingsApp(tt *testing.T, change func(*config.Settings)) *App {
	tt.Helper()
	settings := config.Defaults()
	change(&settings)
	return New(Config{
		Version:      "3.0.0-dev",
		Collection:   model.SampleCollection(),
		Environments: StaticEnvironments(model.SampleEnvironments()),
		Environment:  []string{"local.env"},
		UserHost:     "user@host",
		Settings:     &settings,
	})
}

func TestSettingsShapeTheLayout(tt *testing.T) {
	app := settingsApp(tt, func(s *config.Settings) {
		s.Layout = "horizontal"
		s.CollectionBrowser.Position = "right"
		s.Heading.ShowHost = false
		s.Heading.ShowVersion = false
		s.Response.ShowSizeAndTime = false
		s.Spacing = "compact"
	})
	app.openRequest(sampleRequest(tt, "List users"))
	app.current().showResponse(fixedResponse(), nil)
	app.current().phase.Set(exchangeDone)
	t.AssertSnapshot(tt, app, snapW, snapH, "Configured: side by side, collection on the right, legacy compact spacing ignored, no host, version or response size")
}

func TestSettingsHideTheCollectionAndHeading(tt *testing.T) {
	app := settingsApp(tt, func(s *config.Settings) {
		s.CollectionBrowser.ShowOnStartup = false
		s.Heading.Visible = false
	})
	t.AssertSnapshot(tt, app, snapW, snapH, "Configured: no collection browser and no heading row")
}

func TestSidebarGradientWithoutPreview(tt *testing.T) {
	app := settingsApp(tt, func(s *config.Settings) {
		s.SidebarGradient = "lantern"
		s.CommandPalette.ThemePreview = false
	})
	app.openPalette()
	app.palette.PushLevel(sidebarGradientsTitle, app.sidebarGradientItems())
	selected := ""
	for _, item := range app.palette.CurrentLevel().Items {
		if item.Current {
			selected = item.Label
		}
	}
	if selected != "lantern" {
		tt.Fatalf("configured gradient was not selected: %q", selected)
	}
	background := func() string {
		buf := t.SerializeBuffer(t.RenderToBuffer(app, snapW, snapH), snapW, snapH)
		return buf.Cells[0].Bg
	}
	before := background()
	app.palette.CurrentLevel().ListState.SelectIndex(0)
	pressOn(tt, app, "palette-input", "down") // Off must not preview.
	if got := background(); got != before {
		tt.Fatalf("preview disabled, but background changed from %s to %s", before, got)
	}
	pressOn(tt, app, "palette-input", "enter")
	theme, _ := t.GetTheme("galaxy")
	if got := background(); !strings.EqualFold(got, theme.Background.Hex()) {
		tt.Fatalf("selecting Off without previews gave %s, want %s", got, theme.Background.Hex())
	}
}

func TestHeadingHostnameIsMarkup(tt *testing.T) {
	app := settingsApp(tt, func(s *config.Settings) { s.Heading.Hostname = "[i]tempest[/i]" })
	first := t.RenderToPlainString(app, snapW, snapH)
	first, _, _ = strings.Cut(first, "\n")
	if !strings.Contains(first, "tempest") || strings.Contains(first, "[i]") {
		tt.Fatalf("heading = %q", first)
	}
}

func TestKeymapRebindsActions(tt *testing.T) {
	app := settingsApp(tt, func(s *config.Settings) {
		s.Keymap = map[string]string{"send-request": "ctrl+r", "commands": "ctrl+k,f2"}
	})
	keys := map[string]string{}
	for _, bind := range app.Keybinds() {
		keys[bind.Key] = bind.Name
	}
	if keys["ctrl+r"] != "Send" || keys["ctrl+k"] != "Commands" || keys["f2"] != "Commands" {
		tt.Fatalf("keymap not applied: %v", keys)
	}
	if _, ok := keys["ctrl+j"]; ok {
		tt.Fatal("rebinding send should remove its default key")
	}
	if app.keyHint("send-request") != "ctrl+r" {
		tt.Fatalf("hint = %q", app.keyHint("send-request"))
	}
}

func TestPrettifyJSONSetting(tt *testing.T) {
	app := settingsApp(tt, func(s *config.Settings) { s.Response.PrettifyJSON = false })
	s := app.current()
	s.showResponse(fixedResponse(), nil)
	if got := s.responseBody.GetText(); got != string(fixedResponse().Body) {
		tt.Fatalf("body was reformatted: %q", got)
	}
}

func TestBlinkingCursorSetting(tt *testing.T) {
	settingsApp(tt, func(s *config.Settings) { s.TextInput.BlinkingCursor = false })
	if t.CursorBlink() {
		tt.Fatal("blinking_cursor: false should stop the cursor blinking")
	}
	settingsApp(tt, func(s *config.Settings) { s.TextInput.BlinkingCursor = true })
	if !t.CursorBlink() || t.CurrentCursorBlinkStyle() != t.CursorBlinkPulse {
		tt.Fatal("blinking_cursor: true should make all text cursors pulse")
	}
	pulse := t.CurrentCursorPulseConfig()
	if pulse.MinOpacity != 0.10 || pulse.Period != time.Second {
		tt.Fatalf("cursor should pulse to 10%% once per second, got minimum %g and period %s", pulse.MinOpacity, pulse.Period)
	}
	// Each half-cycle holds for 350 ms, then fades linearly for 150 ms.
	for _, sample := range []struct{ progress, want float64 }{
		{0, 0}, {0.5, 0}, {0.7, 0}, {0.775, 0.25}, {0.85, 0.5}, {1, 1},
	} {
		if got := pulse.Easing(sample.progress); math.Abs(got-sample.want) > 1e-9 {
			tt.Errorf("cursor easing at %g = %g, want %g", sample.progress, got, sample.want)
		}
	}
}

func TestFocusOnRequestOpen(tt *testing.T) {
	app := settingsApp(tt, func(s *config.Settings) { s.Focus.OnRequestOpen = "body" })
	app.openRequest(sampleRequest(tt, "Create user"))
	if got := app.current().requestTab.Peek(); got != "body" {
		tt.Fatalf("request tab = %q, want body", got)
	}
}

func TestCollectionBrowserWidth(tt *testing.T) {
	almost := func(got, want float64) bool { return math.Abs(got-want) < 1e-9 }
	ratio := func(app *App) float64 { return app.sidebarSplit.DividerPosition.Peek() }
	available := float64(snapW - 1) // the split pane's one-cell divider

	// Unset: the default share of the terminal is kept.
	app := settingsApp(tt, func(*config.Settings) {})
	t.RenderToPlainString(app, snapW, snapH)
	if got := ratio(app); !almost(got, sidebarDefaultRatio) {
		tt.Fatalf("unset width: ratio = %v, want %v", got, sidebarDefaultRatio)
	}

	// A configured width in columns sets the sidebar's split ratio, and the
	// divider lands at that column.
	app = settingsApp(tt, func(s *config.Settings) { s.CollectionBrowser.Width = 30 })
	buf := t.RenderToBuffer(app, snapW, snapH)
	if got, want := ratio(app), 30/available; !almost(got, want) {
		tt.Fatalf("width 30: ratio = %v, want %v", got, want)
	}
	divider := -1
	for x := 0; x < snapW; x++ {
		if buf.CellAt(x, 0).Content == "▏" {
			divider = x
			break
		}
	}
	if divider != 30 {
		tt.Fatalf("width 30: divider at column %d, want 30", divider)
	}

	// The width is applied once: a later drag of the divider is kept.
	app.sidebarSplit.SetPosition(0.5)
	t.RenderToPlainString(app, snapW, snapH)
	if got := ratio(app); !almost(got, 0.5) {
		tt.Fatalf("after drag: ratio = %v, want 0.5", got)
	}

	// With the sidebar on the right, the ratio is mirrored.
	app = settingsApp(tt, func(s *config.Settings) {
		s.CollectionBrowser.Position = "right"
		s.CollectionBrowser.Width = 30
	})
	t.RenderToPlainString(app, snapW, snapH)
	if got, want := ratio(app), 1-30/available; !almost(got, want) {
		tt.Fatalf("right position: ratio = %v, want %v", got, want)
	}

	// Widths too small or too large keep sidebarMinPaneSize for each pane.
	for _, sample := range []struct{ width, want int }{
		{5, sidebarMinPaneSize},
		{200, snapW - 1 - sidebarMinPaneSize},
	} {
		app = settingsApp(tt, func(s *config.Settings) { s.CollectionBrowser.Width = sample.width })
		t.RenderToPlainString(app, snapW, snapH)
		if got, want := ratio(app), float64(sample.want)/available; !almost(got, want) {
			tt.Fatalf("width %d: ratio = %v, want %v", sample.width, got, want)
		}
	}

	// A hidden sidebar still records the width for when it is shown.
	app = settingsApp(tt, func(s *config.Settings) {
		s.CollectionBrowser.ShowOnStartup = false
		s.CollectionBrowser.Width = 30
	})
	t.RenderToPlainString(app, snapW, snapH)
	if got, want := ratio(app), 30/available; !almost(got, want) {
		tt.Fatalf("hidden sidebar: ratio = %v, want %v", got, want)
	}
}
