package ui

import (
	"errors"
	"strings"
	"testing"

	t "github.com/darrenburns/terma"

	"github.com/darrenburns/posting/v3/internal/config"
	"github.com/darrenburns/posting/v3/internal/model"
)

func TestDirtyClearsWhenRevertedToBaseline(tt *testing.T) {
	app := testApp()
	app.openRequest(sampleRequest(tt, "Create user"))
	s := app.current()
	p := t.NewPilot(tt, app, snapW, snapH)

	// URL edit + undo returns dirty to false.
	t.RequestFocus(urlInputID)
	p.Advance(0)
	p.Press("end")
	p.Type("/extra")
	if !s.dirty.Peek() {
		tt.Fatal("editing URL should mark session dirty")
	}
	p.Press("ctrl+z")
	if s.dirty.Peek() {
		tt.Fatal("undoing URL edit back to baseline should clear dirty")
	}

	// Method switch and switch back.
	app.setMethod(model.MethodPut)
	if !s.dirty.Peek() {
		tt.Fatal("changing method should mark dirty")
	}
	app.setMethod(model.MethodPost)
	if s.dirty.Peek() {
		tt.Fatal("reverting method should clear dirty")
	}

	// Kind switch HTTP -> GraphQL -> HTTP.
	app.setKind(model.KindGraphQL)
	if !s.dirty.Peek() {
		tt.Fatal("changing kind should mark dirty")
	}
	app.setMethod(model.MethodPost)
	if s.dirty.Peek() {
		tt.Fatal("reverting kind should clear dirty")
	}

	// Body edit + undo.
	s.requestTab.Set("body")
	p.Advance(0)
	t.RequestFocus("req-body-text")
	p.Advance(0)
	p.Type("x")
	if !s.dirty.Peek() {
		tt.Fatal("editing body should mark dirty")
	}
	p.Press("ctrl+z")
	if s.dirty.Peek() {
		tt.Fatal("undoing body edit should clear dirty")
	}

	// Header toggle off then back on.
	row := s.headers.rows.Peek()[0]
	s.headers.toggle(row.id)
	if !s.dirty.Peek() {
		tt.Fatal("toggling header should mark dirty")
	}
	s.headers.toggle(row.id)
	if s.dirty.Peek() {
		tt.Fatal("toggling header back should clear dirty")
	}

	// Untitled blank tab typed then cleared returns to pristine.
	app.newTab()
	blank := app.current()
	t.RequestFocus(urlInputID)
	p.Advance(0)
	p.Type("abc")
	if !blank.dirty.Peek() || blank.isPristine() {
		tt.Fatal("typed blank tab should be dirty and non-pristine")
	}
	p.Press("backspace", "backspace", "backspace")
	if blank.dirty.Peek() || !blank.isPristine() {
		tt.Fatalf("cleared blank tab should be clean and pristine: dirty=%v pristine=%v", blank.dirty.Peek(), blank.isPristine())
	}
}

func TestNoOpControlsDoNotDirtyOrPromotePreview(tt *testing.T) {
	app := testApp()
	app.openRequest(sampleRequest(tt, "List users"))
	s := app.current()
	if !s.preview.Peek() || s.dirty.Peek() {
		tt.Fatal("opened request should start as clean preview")
	}

	// Clicking the already-active Body type ("None") or Auth type ("None") must be a no-op.
	s.requestTab.Set("body")
	p := t.NewPilot(tt, app, snapW, snapH)
	p.Click(tabID("req-body-type", string(model.BodyNone)))
	if s.dirty.Peek() || !s.preview.Peek() {
		tt.Fatal("clicking already-active body type dirtied or promoted preview")
	}
	s.requestTab.Set("auth")
	p.Advance(0)
	p.Click(tabID("req-auth-type", string(model.AuthNone)))
	if s.dirty.Peek() || !s.preview.Peek() {
		tt.Fatal("clicking already-active auth type dirtied or promoted preview")
	}

	// Removing the trailing blank row in headers must be a no-op.
	rows := s.headers.rows.Peek()
	trailing := rows[len(rows)-1]
	s.headers.remove(trailing.id)
	if s.dirty.Peek() || !s.preview.Peek() {
		tt.Fatal("removing trailing blank header row dirtied or promoted preview")
	}

	// Removing from an empty multipart list must be a no-op.
	multipartView{app: app, session: s}.remove()
	if s.dirty.Peek() || !s.preview.Peek() {
		tt.Fatal("removing from empty multipart list dirtied or promoted preview")
	}
}

func TestCloseCleanTabClosesImmediatelyWithoutPrompt(tt *testing.T) {
	app := testApp()
	app.openRequest(sampleRequest(tt, "List users"))
	app.keepSession(app.active.Peek())
	app.openRequest(sampleRequest(tt, "Get user"))
	p := t.NewPilot(tt, app, snapW, snapH)

	p.Press("alt+w")
	if app.overlay.Peek() != "" {
		tt.Fatalf("clean tab opened overlay %q", app.overlay.Peek())
	}
	assertTabs(tt, app, "List users")
}

func TestCloseDirtySavedTabSaveDiscardCancel(tt *testing.T) {
	store := &recordingStore{}
	app := storeApp(store)
	app.openRequest(sampleRequest(tt, "List users"))
	s := app.current()
	s.url.SetText("https://edited.test/users")
	s.urlEdited()
	p := t.NewPilot(tt, app, snapW, snapH)

	// alt+w opens close-confirm focused on Save; left/right move between buttons.
	p.Press("alt+w")
	if app.overlay.Peek() != "close-confirm" {
		tt.Fatalf("overlay = %q, want close-confirm", app.overlay.Peek())
	}
	if got := p.FocusedID(); got != "close-save" {
		tt.Fatalf("focused = %q, want close-save", got)
	}
	p.Press("left")
	if got := p.FocusedID(); got != "close-discard" {
		tt.Fatalf("after left focused = %q, want close-discard", got)
	}
	p.Press("left")
	if got := p.FocusedID(); got != "close-cancel" {
		tt.Fatalf("after second left focused = %q, want close-cancel", got)
	}
	p.Press("right")
	if got := p.FocusedID(); got != "close-discard" {
		tt.Fatalf("after right focused = %q, want close-discard", got)
	}

	// Escape cancels without closing or saving.
	p.Press("escape")
	if app.overlay.Peek() != "" || len(store.saved) != 0 || app.current() != s {
		tt.Fatal("escape did not cancel close cleanly")
	}

	// Failed save keeps the tab open and dirty.
	store.fail = errors.New("disk full")
	p.Press("alt+w", "s")
	if app.overlay.Peek() != "" || app.current() != s || !s.dirty.Peek() {
		tt.Fatal("failed save should keep dirty tab open")
	}
	store.fail = nil

	// Save & close writes to store and closes the tab.
	p.Press("alt+w", "enter")
	if app.overlay.Peek() != "" || len(store.saved) != 1 || store.saved[0] != "users/list-users.posting.yaml" {
		tt.Fatalf("save & close: overlay=%q saved=%v", app.overlay.Peek(), store.saved)
	}
	if app.current() == s || !app.current().isPristine() {
		tt.Fatal("closing the only tab should leave a fresh pristine tab")
	}

	// Discard closes without saving.
	app.openRequest(sampleRequest(tt, "Get user"))
	s2 := app.current()
	s2.url.SetText("https://discarded.test")
	s2.urlEdited()
	p.Advance(0)
	p.Press("alt+w", "d")
	if app.overlay.Peek() != "" || len(store.saved) != 1 || app.current() == s2 {
		tt.Fatalf("discard failed: overlay=%q saved=%v", app.overlay.Peek(), store.saved)
	}
}

func TestCloseDirtyUntitledTabSaveChaining(tt *testing.T) {
	store := &recordingStore{}
	app := storeApp(store)
	s := app.current()
	s.url.SetText("https://scratch.test/items")
	s.urlEdited()
	p := t.NewPilot(tt, app, snapW, snapH)

	// Pressing Save opens saveOverlay; pressing Escape aborts the close.
	p.Press("alt+w", "s")
	if app.overlay.Peek() != "save" || p.FocusedID() != "save-name" {
		tt.Fatalf("expected save dialog focused on save-name, got overlay=%q focus=%q", app.overlay.Peek(), p.FocusedID())
	}
	p.Press("escape")
	if app.overlay.Peek() != "" || app.current() != s || !s.dirty.Peek() {
		tt.Fatal("cancelling save dialog should abort closing the untitled tab")
	}

	// Submitting saveOverlay saves the request and finishes closing the tab.
	p.Press("alt+w", "s")
	p.Type("Scratch items")
	p.Press("enter")
	if app.overlay.Peek() != "" {
		tt.Fatalf("save dialog stayed open: %q", app.overlay.Peek())
	}
	// Like Save, the dialog offers the folder under the sidebar's cursor.
	want := "scratch-items.posting.yaml"
	if folder := app.cursorFolder(); folder != "" {
		want = folder + "/" + want
	}
	if len(store.saved) != 1 || store.saved[0] != want {
		tt.Fatalf("saved = %v", store.saved)
	}
	if app.current() == s || !app.current().isPristine() {
		tt.Fatal("untitled tab did not close after saving")
	}
}

func TestClickCloseOnInactiveDirtyTabRevealsAndPrompts(tt *testing.T) {
	app := testApp()
	app.openRequest(sampleRequest(tt, "List users"))
	dirty := app.current()
	dirty.url.SetText("https://dirty.test")
	dirty.urlEdited()
	app.openRequest(sampleRequest(tt, "Get user"))
	app.keepSession(app.active.Peek())

	p := t.NewPilot(tt, app, snapW, snapH)
	bounds, _ := p.Bounds(sessionTabsID)
	x, y := findText(tt, p.ScreenText(), "List users", bounds.X, bounds.X+bounds.Width)
	row := []rune(strings.Split(p.ScreenText(), "\n")[y])
	closeX := x
	for row[closeX] != '✕' {
		closeX++
	}
	p.ClickAt(closeX, y)
	if app.overlay.Peek() != "close-confirm" {
		tt.Fatalf("overlay = %q, want close-confirm", app.overlay.Peek())
	}
	if app.current() != dirty {
		tt.Fatal("clicking close on an inactive dirty tab should reveal it behind the prompt")
	}
	p.Press("d")
	assertTabs(tt, app, "Get user")
}

func TestCloseAndQuitFromCommandPaletteFocusesModal(tt *testing.T) {
	app := testApp()
	app.openRequest(sampleRequest(tt, "List users"))
	app.current().url.SetText("https://dirty.test")
	app.current().urlEdited()
	p := t.NewPilot(tt, app, snapW, snapH)

	runPalette := func(query string) {
		tt.Helper()
		p.Press("ctrl+p")
		p.Type(query)
		p.Press("enter")
	}

	runPalette("Close request tab")
	if app.overlay.Peek() != "close-confirm" || p.FocusedID() != "close-save" {
		tt.Fatalf("palette close: overlay=%q focus=%q", app.overlay.Peek(), p.FocusedID())
	}
	p.Press("escape")

	runPalette("Quit Posting")
	if app.overlay.Peek() != "close-confirm" || p.FocusedID() != "close-save" {
		tt.Fatalf("palette quit: overlay=%q focus=%q", app.overlay.Peek(), p.FocusedID())
	}
	if !strings.Contains(p.ScreenText(), "Quit with unsaved changes?") {
		tt.Fatalf("quit modal title missing:\n%s", p.ScreenText())
	}
}

func TestCloseTabWithActiveStreamWarnsAndPreservesOnCancel(tt *testing.T) {
	app, s, updates := streamApp(tt)
	tt.Cleanup(s.Stop)
	app.toggleStream()
	drainUntil(tt, updates, func() bool { return s.streaming.Peek() == streamOpen && bodyHas(s, "hi") })

	p := t.NewPilot(tt, app, snapW, snapH)
	// Clean tab with live stream shows Disconnect & close, focused on Cancel (no Save button).
	p.Press("alt+w")
	if app.overlay.Peek() != "close-confirm" {
		tt.Fatalf("overlay = %q, want close-confirm", app.overlay.Peek())
	}
	if got := p.FocusedID(); got != "close-cancel" {
		tt.Fatalf("stream-only prompt focused %q, want close-cancel", got)
	}
	screen := p.ScreenText()
	if !strings.Contains(screen, "Disconnect active stream?") || strings.Contains(screen, "[Save]") {
		tt.Fatalf("unexpected stream-only modal:\n%s", screen)
	}

	// Cancel keeps the stream alive.
	p.Press("escape")
	if s.phase.Peek() != exchangeSending || s.streaming.Peek() != streamOpen {
		tt.Fatal("cancelling stream close prompt interrupted the active stream")
	}

	// Dirty tab with live stream shows Save/Discard/Cancel plus the stream warning.
	s.url.SetText("localhost:50052")
	s.urlEdited()
	p.Advance(0)
	p.Press("alt+w")
	if got := p.FocusedID(); got != "close-save" {
		tt.Fatalf("dirty+stream prompt focused %q, want close-save", got)
	}
	if !strings.Contains(p.ScreenText(), "active gRPC stream will be disconnected") {
		tt.Fatalf("stream warning missing from dirty close modal:\n%s", p.ScreenText())
	}

	// Discard disconnects and closes.
	p.Press("d")
	if s.phase.Peek() != exchangeCancelled || app.current() == s {
		tt.Fatal("discard did not cancel stream and close tab")
	}
}

func TestQuitCleanExitsAndMultiDirtySaveAllStepsThroughUntitled(tt *testing.T) {
	// Clean app exits immediately.
	clean := testApp()
	quitCount := 0
	clean.quit = func() { quitCount++ }
	clean.requestQuit()
	if quitCount != 1 {
		tt.Fatalf("clean quit called %d times, want 1", quitCount)
	}

	// Multi-tab dirty quit: 1 saved file + 2 untitled tabs.
	store := &recordingStore{}
	app := storeApp(store)
	quitCount = 0
	app.quit = func() { quitCount++ }

	app.openRequest(sampleRequest(tt, "List users"))
	app.current().url.SetText("https://saved-dirty.test/users")
	app.current().urlEdited()

	app.newTab()
	app.current().url.SetText("https://untitled-one.test")
	app.current().urlEdited()

	app.newTab()
	app.current().url.SetText("https://untitled-two.test")
	app.current().urlEdited()

	p := t.NewPilot(tt, app, snapW, snapH)
	app.requestQuit()
	p.Advance(0)
	if app.overlay.Peek() != "close-confirm" {
		tt.Fatalf("overlay = %q, want close-confirm", app.overlay.Peek())
	}
	if !strings.Contains(p.ScreenText(), "3 requests have unsaved changes:") || !strings.Contains(p.ScreenText(), "Save all") {
		tt.Fatalf("multi-tab quit modal missing summary:\n%s", p.ScreenText())
	}

	// Save all saves the existing file immediately, then opens saveOverlay (1 of 2).
	p.Press("s")
	if len(store.saved) != 1 || store.saved[0] != "users/list-users.posting.yaml" {
		tt.Fatalf("expected saved file to be written first, got %v", store.saved)
	}
	if app.overlay.Peek() != "save" || !strings.Contains(p.ScreenText(), "Save request (1 of 2)") {
		tt.Fatalf("expected Save request (1 of 2), overlay=%q:\n%s", app.overlay.Peek(), p.ScreenText())
	}
	p.Type("First draft")
	p.Press("enter")

	// Next untitled tab (2 of 2).
	if app.overlay.Peek() != "save" || !strings.Contains(p.ScreenText(), "Save request (2 of 2)") {
		tt.Fatalf("expected Save request (2 of 2), overlay=%q:\n%s", app.overlay.Peek(), p.ScreenText())
	}
	p.Type("Second draft")
	p.Press("enter")

	if quitCount != 1 {
		tt.Fatalf("quit called %d times after saving all tabs, want 1", quitCount)
	}
	if len(store.saved) != 3 {
		tt.Fatalf("saved = %v, want 3 files", store.saved)
	}
}

func TestQuitMultiDirtyDiscardAllAndCancelMidSave(tt *testing.T) {
	store := &recordingStore{}
	app := storeApp(store)
	quitCount := 0
	app.quit = func() { quitCount++ }

	app.current().url.SetText("https://draft-1.test")
	app.current().urlEdited()
	app.newTab()
	app.current().url.SetText("https://draft-2.test")
	app.current().urlEdited()

	p := t.NewPilot(tt, app, snapW, snapH)
	app.requestQuit()
	p.Advance(0)
	p.Press("s")
	// Cancel during the first untitled save: app stays open.
	p.Press("escape")
	if quitCount != 0 || app.overlay.Peek() != "" || len(store.saved) != 0 {
		tt.Fatal("cancelling save dialog should abort quit")
	}

	// Discard all quits immediately without saving.
	app.requestQuit()
	p.Advance(0)
	p.Press("d")
	if quitCount != 1 || len(store.saved) != 0 {
		tt.Fatalf("discard all: quit=%d saved=%v", quitCount, store.saved)
	}
}

func TestReopenClosedTabRestoresStateOrderAndDirtyEdits(tt *testing.T) {
	app := testApp()
	app.openRequest(sampleRequest(tt, "List users"))
	app.keepSession(app.active.Peek())
	first := app.current()
	first.showResponse(fixedResponse(), nil)
	first.phase.Set(exchangeDone)
	first.requestTab.Set("query")
	first.url.SetText("https://edited-before-discard.test/users")
	first.urlEdited()

	app.openRequest(sampleRequest(tt, "Get user"))
	app.keepSession(app.active.Peek())

	// Switch back to first tab, discard it, then reopen with ctrl+shift+t.
	app.showSession(first.id)
	p := t.NewPilot(tt, app, snapW, snapH)
	p.Press("alt+w", "d")
	assertTabs(tt, app, "Get user")

	// Palette should offer "Reopen closed tab" when stack is non-empty.
	hasReopen := false
	for _, item := range app.paletteItems() {
		if item.Label == "Reopen closed tab" {
			hasReopen = true
		}
	}
	if !hasReopen {
		tt.Fatal("palette should offer Reopen closed tab after closing a tab")
	}

	p.Press("ctrl+shift+t")
	assertTabs(tt, app, "List users, Get user")
	reopened := app.current()
	if reopened.url.GetText() != "https://edited-before-discard.test/users" || !reopened.dirty.Peek() {
		tt.Fatalf("reopened tab lost dirty edits: url=%q dirty=%v", reopened.url.GetText(), reopened.dirty.Peek())
	}
	if reopened.response.Peek() == nil || reopened.requestTab.Peek() != "query" {
		tt.Fatalf("reopened tab lost view/response state: resp=%v tab=%q", reopened.response.Peek() != nil, reopened.requestTab.Peek())
	}

	// Closing the only remaining tab leaves a pristine blank tab; reopening replaces it.
	p.Press("alt+w", "d")
	p.Press("alt+w") // Get user is clean
	if len(app.sessions.Peek()) != 1 || !app.current().isPristine() {
		tt.Fatal("expected single pristine blank tab after closing all tabs")
	}
	p.Press("ctrl+shift+t")
	assertTabs(tt, app, "Get user")
	p.Press("ctrl+shift+t")
	assertTabs(tt, app, "List users, Get user")
}

func TestTabsConfirmSettings(tt *testing.T) {
	// confirm_close: "collection" skips untitled tabs, still prompts for saved files.
	app := settingsApp(tt, func(s *config.Settings) {
		s.Tabs.ConfirmClose = "collection"
	})
	p := t.NewPilot(tt, app, snapW, snapH)
	app.current().url.SetText("https://scratch.test")
	app.current().urlEdited()
	p.Advance(0)
	p.Press("alt+w")
	if app.overlay.Peek() != "" || !app.current().isPristine() {
		tt.Fatal("collection mode should close untitled scratch tab without prompting")
	}
	// Scratch tab is still recoverable via ctrl+shift+t.
	p.Press("ctrl+shift+t")
	if app.current().url.GetText() != "https://scratch.test" {
		tt.Fatalf("reopened scratch url = %q", app.current().url.GetText())
	}

	app.openRequest(sampleRequest(tt, "List users"))
	app.current().url.SetText("https://collection-edit.test")
	app.current().urlEdited()
	p.Advance(0)
	p.Press("alt+w")
	if app.overlay.Peek() != "close-confirm" {
		tt.Fatal("collection mode must still prompt for edited collection requests")
	}
	p.Press("escape")

	// confirm_close: "never" skips saved files too.
	app.settings.Tabs.ConfirmClose = "never"
	p.Press("alt+w")
	if app.overlay.Peek() != "" {
		tt.Fatal("never mode should close dirty saved tab without prompting")
	}

	// confirm_quit: false exits immediately even with dirty tabs.
	app.settings.Tabs.ConfirmClose = "always"
	app.settings.Tabs.ConfirmQuit = false
	quitCount := 0
	app.quit = func() { quitCount++ }
	app.openRequest(sampleRequest(tt, "Get user"))
	app.current().url.SetText("https://dirty-quit.test")
	app.current().urlEdited()
	app.requestQuit()
	if quitCount != 1 || app.overlay.Peek() != "" {
		tt.Fatalf("confirm_quit=false: quit=%d overlay=%q", quitCount, app.overlay.Peek())
	}

	// confirm_active_streams: false closes clean streaming tabs without prompting.
	sApp, s, updates := streamApp(tt)
	tt.Cleanup(s.Stop)
	sApp.settings.Tabs.ConfirmActiveStreams = false
	sApp.toggleStream()
	drainUntil(tt, updates, func() bool { return s.streaming.Peek() == streamOpen && bodyHas(s, "hi") })
	sApp.requestCloseSession(s.id)
	if sApp.overlay.Peek() != "" || s.phase.Peek() != exchangeCancelled {
		tt.Fatalf("confirm_active_streams=false should close without prompt: overlay=%q phase=%v", sApp.overlay.Peek(), s.phase.Peek())
	}
}

func TestReopenClosedTabEdgeCases(tt *testing.T) {
	store := &recordingStore{}
	app := storeApp(store)

	// Reopening a closed tab whose file was deleted opens it detached and dirty.
	req := sampleRequest(tt, "Get user")
	app.openRequest(req)
	app.keepSession(app.active.Peek())
	app.closeSession(app.active.Peek())
	app.deleteRequests([]string{req.File})
	app.reopenClosedTab()
	if s := app.current(); s.file.Peek() != "" || !s.dirty.Peek() || s.title.Peek() != "Get user" {
		tt.Fatalf("reopened deleted file: file=%q dirty=%v title=%q", s.file.Peek(), s.dirty.Peek(), s.title.Peek())
	}

	// Reopening a closed dirty tab when the same file is already open and edited
	// reopens it detached so neither set of edits is lost.
	app.openRequest(sampleRequest(tt, "List users"))
	first := app.current()
	first.url.SetText("https://first-edit.test")
	first.urlEdited()
	app.closeSession(first.id)

	app.openRequest(sampleRequest(tt, "List users"))
	second := app.current()
	second.url.SetText("https://second-edit.test")
	second.urlEdited()

	app.reopenClosedTab()
	reopened := app.current()
	if reopened == second || reopened.file.Peek() != "" || !reopened.dirty.Peek() || reopened.url.GetText() != "https://first-edit.test" {
		tt.Fatalf("conflicting dirty reopen: same=%v file=%q dirty=%v url=%q", reopened == second, reopened.file.Peek(), reopened.dirty.Peek(), reopened.url.GetText())
	}
	if second.url.GetText() != "https://second-edit.test" || second.file.Peek() != "users/list-users.posting.yaml" {
		tt.Fatalf("existing dirty tab was overwritten: url=%q file=%q", second.url.GetText(), second.file.Peek())
	}
}

func TestImportCurlPreservesSavedBaseline(tt *testing.T) {
	app := testApp()
	app.openRequest(sampleRequest(tt, "Get user"))
	s := app.current()
	origURL := s.url.GetText()

	app.importCurl("curl https://imported.test/other")
	if !s.dirty.Peek() || s.file.Peek() != "users/get-user.posting.yaml" {
		tt.Fatalf("curl import over saved request: dirty=%v file=%q", s.dirty.Peek(), s.file.Peek())
	}
	if s.baseline == nil || s.baseline.URL != origURL {
		tt.Fatalf("curl import should keep saved baseline URL %q, got %+v", origURL, s.baseline)
	}
}

// Terma exits on ctrl+c without asking, so Run starts the UI again with the
// quit prompt when there is something to confirm.
func TestCtrlCIsConfirmedBeforeQuitting(tt *testing.T) {
	run := func(app *App, onExit ...func()) int {
		tt.Helper()
		runs := 0
		app.runUI = func(t.Widget) error {
			if runs < len(onExit) && onExit[runs] != nil {
				onExit[runs]()
			}
			runs++
			if runs > 5 {
				tt.Fatal("the UI kept restarting")
			}
			return nil
		}
		if err := app.Run(); err != nil {
			tt.Fatal(err)
		}
		return runs
	}
	dirty := func(app *App) {
		app.current().url.SetText("https://draft.test")
		app.current().urlEdited()
	}

	if runs := run(testApp()); runs != 1 {
		tt.Fatalf("a clean app ran %d times, want 1", runs)
	}

	// ctrl+c with unsaved changes comes back with the prompt; ctrl+c again quits.
	app := testApp()
	dirty(app)
	prompted := false
	runs := run(app, nil, func() {
		prompt := app.closeState.Peek()
		prompted = app.overlay.Peek() == "close-confirm" && prompt.quit && len(prompt.dirtyIDs) == 1
	})
	if runs != 2 || !prompted {
		tt.Fatalf("dirty ctrl+c: runs=%d prompted=%v", runs, prompted)
	}

	// Cancelling the prompt keeps the app open, and a later ctrl+c asks again.
	app = testApp()
	dirty(app)
	if runs := run(app, nil, app.cancelClosePrompt); runs != 3 {
		tt.Fatalf("cancel then ctrl+c twice: runs=%d, want 3", runs)
	}

	// Quitting from the prompt isn't asked about again.
	app = testApp()
	dirty(app)
	if runs := run(app, nil, app.discardClosePrompt); runs != 2 {
		tt.Fatalf("discard & quit: runs=%d, want 2", runs)
	}

	// The prompt replaces a dialog that was open.
	app = testApp()
	dirty(app)
	app.overlay.Set("help")
	if runs := run(app); runs != 2 || app.overlay.Peek() != "close-confirm" {
		tt.Fatalf("ctrl+c over a dialog: runs=%d overlay=%q", runs, app.overlay.Peek())
	}

	app = settingsApp(tt, func(s *config.Settings) { s.Tabs.ConfirmQuit = false })
	dirty(app)
	if runs := run(app); runs != 1 {
		tt.Fatalf("confirm_quit=false ran %d times, want 1", runs)
	}
}

// Saving a new request from the Save dialog mustn't finish a close whose own
// Save dialog was replaced by something else.
func TestPlainSaveDropsAbandonedCloseQueue(tt *testing.T) {
	store := &recordingStore{}
	app := storeApp(store)
	s := app.current()
	s.url.SetText("https://scratch.test/items")
	s.urlEdited()
	p := t.NewPilot(tt, app, snapW, snapH)
	p.Press("alt+w", "s")
	if app.overlay.Peek() != "save" || app.pendingSave == nil {
		tt.Fatalf("expected the chained save dialog, overlay=%q", app.overlay.Peek())
	}
	app.overlay.Set("help")
	p.Advance(0)
	p.Press("escape")

	app.saveRequest()
	p.Advance(0)
	p.Type("Scratch items")
	p.Press("enter")
	if len(store.saved) != 1 || app.current() != s {
		tt.Fatalf("a plain save closed the tab: saved=%v", store.saved)
	}
}
