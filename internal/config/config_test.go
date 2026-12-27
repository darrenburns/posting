package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDefaultsWithoutAFile(t *testing.T) {
	s, warnings := load(filepath.Join(t.TempDir(), "missing.yaml"), nil)
	if len(warnings) > 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	if !reflect.DeepEqual(s, Defaults()) {
		t.Fatalf("settings differ from defaults:\n%+v", s)
	}
}

func TestLoadsPosting2Config(t *testing.T) {
	s, warnings := load("../../tests/sample-configs/modified_config.yaml", nil)
	if len(warnings) > 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	if s.Layout != "horizontal" || s.Focus.OnStartup != "collection" || s.Focus.OnResponse != "body" {
		t.Errorf("layout/focus = %q %+v", s.Layout, s.Focus)
	}
	if s.Heading.Visible || s.Response.ShowSizeAndTime || s.WatchEnvFiles {
		t.Errorf("booleans not applied: %+v", s)
	}
	// Settings missing from the file keep their defaults.
	if !s.Response.PrettifyJSON || !s.Heading.ShowHost || s.CollectionBrowser.Position != "left" {
		t.Errorf("defaults lost: %+v", s)
	}
}

func TestEnvironmentOverridesTheFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(file, []byte("theme: nord\nsidebar_gradient: lantern\nspacing: compact\nheading:\n  show_host: true\nkeymap:\n  send-request: ctrl+r\n"), 0o644)
	fromFile, warnings := load(file, nil)
	if fromFile.SidebarGradient != "lantern" || len(warnings) != 0 {
		t.Fatalf("sidebar_gradient from file = %q, warnings: %v", fromFile.SidebarGradient, warnings)
	}
	if fromFile.Spacing != "compact" {
		t.Fatalf("legacy spacing setting should still load: %q", fromFile.Spacing)
	}
	s, warnings := load(file, []string{
		"POSTING_THEME=dracula",
		"POSTING_SIDEBAR_GRADIENT=off",
		"POSTING_HEADING__SHOW_HOST=false",
		"POSTING_RESPONSE__PRETTIFY_JSON=0",
		"POSTING_NERD_FONTS=true",
		"POSTING_CONFIG_FILE=/elsewhere.yaml",
		"POSTING_EMPTY=",
		"UNRELATED=1",
	})
	if len(warnings) > 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	if s.SidebarGradient != "off" {
		t.Fatalf("sidebar_gradient env override = %q", s.SidebarGradient)
	}
	if s.Theme != "dracula" || s.Heading.ShowHost || s.Response.PrettifyJSON {
		t.Errorf("env overrides not applied: theme=%q heading=%+v response=%+v", s.Theme, s.Heading, s.Response)
	}
	if s.NerdFonts == nil || !*s.NerdFonts {
		t.Error("nerd_fonts should be set")
	}
	if got := s.KeysFor("send-request", "ctrl+j"); !reflect.DeepEqual(got, []string{"ctrl+r"}) {
		t.Errorf("keymap = %v", got)
	}
	if got := s.KeysFor("save-request", "ctrl+s"); !reflect.DeepEqual(got, []string{"ctrl+s"}) {
		t.Errorf("default keys = %v", got)
	}
}

func TestInvalidValuesFallBack(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(file, []byte("layout: diagonal\nfocus:\n  on_startup: nowhere\n"), 0o644)
	s, warnings := load(file, nil)
	if s.Layout != "vertical" || s.Focus.OnStartup != "url" || len(warnings) != 2 {
		t.Fatalf("layout=%q focus=%q warnings=%v", s.Layout, s.Focus.OnStartup, warnings)
	}

	os.WriteFile(file, []byte("layout: [not a string\n"), 0o644)
	s, warnings = load(file, nil)
	if !reflect.DeepEqual(s, Defaults()) || len(warnings) != 1 {
		t.Fatalf("unreadable file: warnings=%v", warnings)
	}
}

func TestCollectionBrowserWidth(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(file, []byte("collection_browser:\n  width: 30\n"), 0o644)
	s, warnings := load(file, nil)
	if len(warnings) != 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	if s.CollectionBrowser.Width != 30 {
		t.Fatalf("width from file = %d", s.CollectionBrowser.Width)
	}

	s, warnings = load(file, []string{"POSTING_COLLECTION_BROWSER__WIDTH=42"})
	if len(warnings) != 0 {
		t.Fatalf("env warnings: %v", warnings)
	}
	if s.CollectionBrowser.Width != 42 {
		t.Fatalf("width from env = %d", s.CollectionBrowser.Width)
	}

	os.WriteFile(file, []byte("collection_browser:\n  width: -5\n"), 0o644)
	s, warnings = load(file, nil)
	if s.CollectionBrowser.Width != 0 || len(warnings) != 1 {
		t.Fatalf("negative width: width=%d warnings=%v", s.CollectionBrowser.Width, warnings)
	}
}

func TestUseNerdFonts(t *testing.T) {
	env := func(vars map[string]string) func(string) (string, bool) {
		return func(name string) (string, bool) { v, ok := vars[name]; return v, ok }
	}
	s := Defaults()
	if s.UseNerdFonts(env(map[string]string{"TERM_PROGRAM": "iTerm.app"})) {
		t.Error("nerd fonts should be off outside Ghostty by default")
	}
	for _, vars := range []map[string]string{
		{"TERM_PROGRAM": "ghostty"},
		{"TERM": "xterm-ghostty"},
		{"TERM_PROGRAM": "tmux", "GHOSTTY_RESOURCES_DIR": "/Applications/Ghostty.app/Contents/Resources/ghostty"},
	} {
		if !s.UseNerdFonts(env(vars)) {
			t.Errorf("nerd fonts should be on with %v", vars)
		}
	}
	off := false
	s.NerdFonts = &off
	if s.UseNerdFonts(env(map[string]string{"TERM_PROGRAM": "ghostty"})) {
		t.Error("nerd_fonts: false should win over Ghostty")
	}
	on := true
	s.NerdFonts = &on
	if !s.UseNerdFonts(env(nil)) {
		t.Error("nerd_fonts: true should turn them on anywhere")
	}
}

func TestLoadPreservesBooleanLookingStrings(t *testing.T) {
	t.Setenv("POSTING_CONFIG_FILE", filepath.Join(t.TempDir(), "missing.yaml"))
	for _, value := range []string{"1", "0", "yes", "no", "on", "off", "TRUE", "FALSE"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("POSTING_SSL__PASSWORD", value)
			t.Setenv("POSTING_HEADING__HOSTNAME", value)
			t.Setenv("POSTING_HEADING__SHOW_HOST", value)
			s, warnings := Load()
			if len(warnings) != 0 {
				t.Fatalf("warnings: %v", warnings)
			}
			if s.SSL.Password != value {
				t.Errorf("password = %q, want %q", s.SSL.Password, value)
			}
			if s.Heading.Hostname != value {
				t.Errorf("hostname = %q, want %q", s.Heading.Hostname, value)
			}
			wantBool := value == "1" || value == "yes" || value == "on" || value == "TRUE"
			if s.Heading.ShowHost != wantBool {
				t.Errorf("show_host = %v, want %v", s.Heading.ShowHost, wantBool)
			}
		})
	}
}

func TestTabsSettings(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(file, []byte("tabs:\n  confirm_close: collection\n  confirm_quit: false\n  confirm_active_streams: false\n"), 0o644)
	s, warnings := load(file, nil)
	if len(warnings) != 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	if s.Tabs.ConfirmClose != "collection" || s.Tabs.ConfirmQuit || s.Tabs.ConfirmActiveStreams {
		t.Fatalf("tabs = %+v", s.Tabs)
	}

	s, warnings = load(file, []string{
		"POSTING_TABS__CONFIRM_CLOSE=never",
		"POSTING_TABS__CONFIRM_QUIT=true",
		"POSTING_TABS__CONFIRM_ACTIVE_STREAMS=1",
	})
	if len(warnings) != 0 {
		t.Fatalf("env warnings: %v", warnings)
	}
	if s.Tabs.ConfirmClose != "never" || !s.Tabs.ConfirmQuit || !s.Tabs.ConfirmActiveStreams {
		t.Fatalf("env tabs = %+v", s.Tabs)
	}

	os.WriteFile(file, []byte("tabs:\n  confirm_close: bogus\n"), 0o644)
	s, warnings = load(file, nil)
	if s.Tabs.ConfirmClose != "always" || len(warnings) != 1 {
		t.Fatalf("invalid confirm_close: tabs=%+v warnings=%v", s.Tabs, warnings)
	}
}
