package ui

import (
	"fmt"
	"slices"

	t "github.com/darrenburns/terma"

	"github.com/darrenburns/posting/v3/internal/model"
)

const (
	closeListLimit = 5
	maxClosedTabs  = 20
)

// hasLiveStream reports whether the session holds an active WebSocket, gRPC
// stream or live SSE stream that closing would disconnect.
func (s *Session) hasLiveStream() bool {
	if s.phase.Peek() != exchangeSending {
		return false
	}
	return s.socket != nil || s.stream != nil || s.streaming.Peek() != streamNone || s.live
}

func (s *Session) streamLabel() string {
	switch {
	case s.socket != nil:
		return "WebSocket connection"
	case s.stream != nil || s.streaming.Peek() != streamNone:
		return "gRPC stream"
	default:
		return "live stream"
	}
}

// closePrompt describes a pending tab-close or quit confirmation modal.
type closePrompt struct {
	ids       []int // all tabs to close once confirmed
	dirtyIDs  []int // subset requiring unsaved-changes confirmation
	streamIDs []int // subset with active live streams
	quit      bool  // exit Posting when the operation finishes
}

// saveQueue tracks untitled tabs being saved one-by-one through saveOverlay
// before finishing a close or quit operation.
type saveQueue struct {
	closeIDs  []int
	remaining []int
	total     int
	quit      bool
}

// closedTab stores enough of a closed tab to restore it with reopenClosedTab.
type closedTab struct {
	request        model.Request
	baseline       *model.Request
	dirty          bool
	index          int
	response       *model.Response
	sent           model.Request
	responseStatus model.Status
	fromHistory    *model.HistoryEntry
	requestTab     string
	responseTab    string
}

func (a *App) sessionByID(id int) *Session {
	for _, s := range a.sessions.Peek() {
		if s.id == id {
			return s
		}
	}
	return nil
}

// needsUnsavedConfirm reports whether s has unsaved edits that tabs.confirm_close
// asks to confirm before discarding.
func (a *App) needsUnsavedConfirm(s *Session) bool {
	if !s.dirty.Peek() {
		return false
	}
	switch a.settings.Tabs.ConfirmClose {
	case "never":
		return false
	case "collection":
		return s.file.Peek() != ""
	default:
		return true
	}
}

// needsStreamConfirm reports whether s has an active stream that
// tabs.confirm_active_streams asks to confirm before disconnecting.
func (a *App) needsStreamConfirm(s *Session) bool {
	return a.settings.Tabs.ConfirmActiveStreams && s.hasLiveStream()
}

// requestCloseSession closes tab id, prompting first if it has unsaved changes
// or an active stream according to settings.
func (a *App) requestCloseSession(id int) {
	a.requestCloseSessions([]int{id}, false)
}

// requestQuit exits Posting, prompting first when tabs.confirm_quit is enabled
// and any open tab has unsaved changes or an active stream.
func (a *App) requestQuit() {
	if !a.settings.Tabs.ConfirmQuit {
		a.exitApp()
		return
	}
	sessions := a.sessions.Peek()
	ids := make([]int, len(sessions))
	for i, s := range sessions {
		ids[i] = s.id
	}
	a.requestCloseSessions(ids, true)
}

// interceptQuit is asked when the UI has exited. It reports whether to start
// it again, because it was left with ctrl+c while tabs.confirm_quit wants
// something confirmed; the quit prompt is then showing. A second ctrl+c, at
// that prompt, quits.
func (a *App) interceptQuit() bool {
	if a.exiting || !a.settings.Tabs.ConfirmQuit {
		return false
	}
	if a.overlay.Peek() == "close-confirm" && a.closeState.Peek().quit {
		return false
	}
	// The prompt replaces whatever was open, as it would have been left.
	a.palette.Close(false)
	a.closeOverlay()
	quit := a.quit
	a.quit = nil
	a.requestQuit()
	a.quit = quit
	a.restarted = !a.exiting
	return a.restarted
}

// refocusAfterRestart focuses the URL bar when a prompt shown by restarting
// the UI is cancelled: what had focus before ctrl+c went with the old UI.
func (a *App) refocusAfterRestart() {
	if a.restarted {
		a.restarted = false
		t.RequestFocus(urlInputID)
	}
}

func (a *App) exitApp() {
	a.exiting = true
	for _, s := range a.sessions.Peek() {
		s.Cancel()
	}
	if a.quit != nil {
		a.quit()
	}
}

// requestCloseSessions closes the tabs in ids (or exits if quit is true),
// prompting once if any tab needs unsaved-changes or active-stream confirmation.
func (a *App) requestCloseSessions(ids []int, quit bool) {
	var existing, dirtyIDs, streamIDs []int
	for _, id := range ids {
		s := a.sessionByID(id)
		if s == nil {
			continue
		}
		existing = append(existing, id)
		if a.needsUnsavedConfirm(s) {
			dirtyIDs = append(dirtyIDs, id)
		}
		if a.needsStreamConfirm(s) {
			streamIDs = append(streamIDs, id)
		}
	}
	if len(dirtyIDs) == 0 && len(streamIDs) == 0 {
		if quit {
			a.exitApp()
			return
		}
		for _, id := range existing {
			a.closeSession(id)
		}
		return
	}
	if len(existing) == 1 {
		a.showSession(existing[0])
	} else if len(dirtyIDs) == 1 {
		a.showSession(dirtyIDs[0])
	}
	a.pendingSave = nil
	a.closeState.Set(closePrompt{
		ids:       existing,
		dirtyIDs:  dirtyIDs,
		streamIDs: streamIDs,
		quit:      quit,
	})
	a.overlay.Set("close-confirm")
	t.RequestFocus(a.closePromptFocusID())
}

func (a *App) closePromptFocusID() string {
	if a.overlay.Peek() != "close-confirm" {
		return ""
	}
	if len(a.closeState.Peek().dirtyIDs) > 0 {
		return "close-save"
	}
	return "close-cancel"
}

func (a *App) cancelClosePrompt() {
	a.pendingSave = nil
	a.closeOverlay()
	a.refocusAfterRestart()
}

func (a *App) discardClosePrompt() {
	prompt := a.closeState.Peek()
	a.pendingSave = nil
	a.closeOverlay()
	if prompt.quit {
		a.exitApp()
		return
	}
	for _, id := range prompt.ids {
		a.closeSession(id)
	}
}

func (a *App) saveAndClosePrompt() {
	prompt := a.closeState.Peek()
	var untitled []int
	savedCount := 0
	lastSavedFile := ""
	for _, id := range prompt.dirtyIDs {
		s := a.sessionByID(id)
		if s == nil || !s.dirty.Peek() {
			continue
		}
		if s.file.Peek() == "" {
			untitled = append(untitled, id)
			continue
		}
		req := s.Snapshot()
		if !a.storeRequest(req) {
			a.closeOverlay()
			return
		}
		s.recordBaseline()
		s.preview.Set(false)
		savedCount++
		lastSavedFile = req.File
	}
	switch savedCount {
	case 0:
	case 1:
		a.notify("Saved "+lastSavedFile, toastSuccess)
	default:
		a.notify(fmt.Sprintf("Saved %d requests", savedCount), toastSuccess)
	}
	if len(untitled) == 0 {
		a.closeOverlay()
		a.completeCloseQueue(prompt.ids, prompt.quit)
		return
	}
	a.pendingSave = &saveQueue{
		closeIDs:  prompt.ids,
		remaining: untitled,
		total:     len(untitled),
		quit:      prompt.quit,
	}
	a.promptNextPendingSave()
}

func (a *App) promptNextPendingSave() {
	q := a.pendingSave
	if q == nil {
		return
	}
	for len(q.remaining) > 0 {
		id := q.remaining[0]
		s := a.sessionByID(id)
		if s == nil || !s.dirty.Peek() {
			q.remaining = q.remaining[1:]
			continue
		}
		a.showSession(id)
		a.save.prefill(s.Snapshot(), a.cursorFolder())
		if q.total > 1 {
			step := q.total - len(q.remaining) + 1
			a.save.title.Set(fmt.Sprintf("Save request (%d of %d)", step, q.total))
		}
		a.overlay.Set("save")
		return
	}
	a.pendingSave = nil
	a.completeCloseQueue(q.closeIDs, q.quit)
}

func (a *App) finishPendingSave() {
	if a.pendingSave == nil {
		return
	}
	if len(a.pendingSave.remaining) > 0 {
		a.pendingSave.remaining = a.pendingSave.remaining[1:]
	}
	a.promptNextPendingSave()
}

func (a *App) cancelSave() {
	a.pendingSave = nil
	a.closeOverlay()
	a.refocusAfterRestart()
}

func (a *App) completeCloseQueue(ids []int, quit bool) {
	if quit {
		a.exitApp()
		return
	}
	for _, id := range ids {
		a.closeSession(id)
	}
}

// ---------------------------------------------------------------------------
// Reopen closed tab stack

func (a *App) recordClosedTab(s *Session, index int) {
	if s.isPristine() {
		return
	}
	entry := closedTab{
		request:        s.Snapshot(),
		dirty:          s.dirty.Peek(),
		index:          index,
		response:       s.response.Peek(),
		sent:           s.sent.Clone(),
		responseStatus: s.responseStatus,
		fromHistory:    s.fromHistory.Peek(),
		requestTab:     s.requestTab.Peek(),
		responseTab:    s.responseTab.Peek(),
	}
	if s.baseline != nil {
		b := s.baseline.Clone()
		entry.baseline = &b
	}
	a.closedTabs = append(a.closedTabs, entry)
	if len(a.closedTabs) > maxClosedTabs {
		a.closedTabs = a.closedTabs[len(a.closedTabs)-maxClosedTabs:]
	}
}

// reopenClosedTab restores the most recently closed non-pristine tab.
func (a *App) reopenClosedTab() {
	if len(a.closedTabs) == 0 {
		a.notify("No closed tabs to reopen", toastInfo)
		return
	}
	entry := a.closedTabs[len(a.closedTabs)-1]
	a.closedTabs = a.closedTabs[:len(a.closedTabs)-1]

	req := entry.request.Clone()
	baseline := entry.baseline
	dirty := entry.dirty
	if req.File != "" {
		if !a.fileExists(req.File) {
			req.File = ""
			baseline = nil
			dirty = true
		} else if existing := a.sessionForFile(req.File); existing != nil {
			if !dirty {
				a.showSession(existing.id)
				return
			}
			if !existing.dirty.Peek() {
				existing.Load(req)
				if baseline != nil {
					b := baseline.Clone()
					existing.baseline = &b
				} else {
					existing.baseline = nil
				}
				existing.dirty.Set(true)
				existing.preview.Set(false)
				a.restoreClosedViewState(existing, entry)
				a.showSession(existing.id)
				return
			}
			// Both tabs have unsaved edits for the same file; reopen detached so
			// neither set of edits is overwritten.
			req.File = ""
			baseline = nil
			dirty = true
		}
	}

	s := a.createSession(req)
	if baseline != nil {
		b := baseline.Clone()
		s.baseline = &b
	} else if dirty {
		s.baseline = nil
	}
	s.dirty.Set(dirty)
	s.preview.Set(false)
	a.restoreClosedViewState(s, entry)

	sessions := append([]*Session(nil), a.sessions.Peek()...)
	if len(sessions) == 1 && sessions[0].isPristine() {
		sessions = []*Session{s}
	} else {
		idx := min(max(entry.index, 0), len(sessions))
		sessions = slices.Insert(sessions, idx, s)
	}
	a.sessions.Set(sessions)
	a.showSession(s.id)
}

func (a *App) restoreClosedViewState(s *Session, entry closedTab) {
	if entry.response != nil {
		s.sent = entry.sent.Clone()
		s.showResponse(entry.response, entry.fromHistory)
		s.phase.Set(exchangeDone)
	}
	if entry.requestTab != "" {
		s.selectRequestTab(entry.requestTab)
	}
	if entry.responseTab != "" && entry.response != nil && slices.Contains(responseTabKeys(s.sent), entry.responseTab) {
		s.responseTab.Set(entry.responseTab)
	}
}

// ---------------------------------------------------------------------------
// Close / quit confirmation overlay

type closeOverlay struct {
	app     *App
	visible bool
}

func (o closeOverlay) Build(ctx t.BuildContext) t.Widget {
	a := o.app
	theme := ctx.Theme()
	prompt := a.closeState.Get()
	hasDirty := len(prompt.dirtyIDs) > 0

	var title string
	switch {
	case prompt.quit && hasDirty:
		title = "Quit with unsaved changes?"
	case prompt.quit:
		if len(prompt.streamIDs) == 1 {
			title = "Quit with active stream?"
		} else {
			title = "Quit with active streams?"
		}
	case hasDirty && len(prompt.dirtyIDs) == 1:
		title = "Unsaved changes"
	case hasDirty:
		title = fmt.Sprintf("Close %d tabs with unsaved changes?", len(prompt.dirtyIDs))
	case len(prompt.streamIDs) == 1:
		title = "Disconnect active stream?"
	default:
		title = "Close tabs with active streams?"
	}

	var body []t.Widget
	switch {
	case len(prompt.dirtyIDs) == 1:
		if s := a.sessionByID(prompt.dirtyIDs[0]); s != nil {
			badge := s.badgeRequest()
			body = append(body, t.Text{
				Wrap: t.WrapSoft,
				Spans: []t.Span{
					{Text: badge.Badge() + " ", Style: t.SpanStyle{Foreground: requestColor(theme, badge), Bold: true}},
					{Text: s.title.Peek(), Style: t.SpanStyle{Foreground: theme.Text, Bold: true}},
					{Text: " has unsaved changes.", Style: t.SpanStyle{Foreground: theme.Text}},
				},
			})
			sub := s.file.Peek()
			if sub == "" {
				sub = "Not saved to a collection yet"
			}
			body = append(body, t.Text{Content: sub, Style: t.Style{ForegroundColor: theme.TextMuted}})
		}
	case len(prompt.dirtyIDs) > 1:
		body = append(body, t.Text{
			Content: fmt.Sprintf("%d requests have unsaved changes:", len(prompt.dirtyIDs)),
			Style:   t.Style{ForegroundColor: theme.Text},
		})
		var rows []t.Widget
		for i, id := range prompt.dirtyIDs {
			if i >= closeListLimit {
				rows = append(rows, t.Text{
					Content: fmt.Sprintf("  and %d more", len(prompt.dirtyIDs)-closeListLimit),
					Style:   t.Style{ForegroundColor: theme.TextMuted},
				})
				break
			}
			s := a.sessionByID(id)
			if s == nil {
				continue
			}
			badge := s.badgeRequest()
			sub := s.file.Peek()
			if sub == "" {
				sub = "not saved"
			}
			rows = append(rows, t.Text{
				Spans: []t.Span{
					{Text: "  " + padRight(badge.Badge(), 4), Style: t.SpanStyle{Foreground: requestColor(theme, badge), Bold: true}},
					{Text: truncate(s.title.Peek(), 28) + "  ", Style: t.SpanStyle{Foreground: theme.Text, Bold: true}},
					{Text: sub, Style: t.SpanStyle{Foreground: theme.TextMuted}},
				},
			})
		}
		body = append(body, t.Column{Children: rows})
	case len(prompt.streamIDs) == 1:
		if s := a.sessionByID(prompt.streamIDs[0]); s != nil {
			badge := s.badgeRequest()
			body = append(body, t.Text{
				Wrap: t.WrapSoft,
				Spans: []t.Span{
					{Text: badge.Badge() + " ", Style: t.SpanStyle{Foreground: requestColor(theme, badge), Bold: true}},
					{Text: s.title.Peek(), Style: t.SpanStyle{Foreground: theme.Text, Bold: true}},
					{Text: " has an active " + s.streamLabel() + ".", Style: t.SpanStyle{Foreground: theme.Text}},
				},
			})
			verb := "Closing this tab"
			if prompt.quit {
				verb = "Quitting"
			}
			body = append(body, t.Text{
				Content: verb + " will disconnect it without saving the log to history.",
				Wrap:    t.WrapSoft,
				Style:   t.Style{ForegroundColor: theme.TextMuted},
			})
		}
	case len(prompt.streamIDs) > 1:
		body = append(body, t.Text{
			Content: fmt.Sprintf("%d tabs have active streams that will be disconnected:", len(prompt.streamIDs)),
			Style:   t.Style{ForegroundColor: theme.Text},
		})
		var rows []t.Widget
		for i, id := range prompt.streamIDs {
			if i >= closeListLimit {
				rows = append(rows, t.Text{
					Content: fmt.Sprintf("  and %d more", len(prompt.streamIDs)-closeListLimit),
					Style:   t.Style{ForegroundColor: theme.TextMuted},
				})
				break
			}
			s := a.sessionByID(id)
			if s == nil {
				continue
			}
			badge := s.badgeRequest()
			rows = append(rows, t.Text{
				Spans: []t.Span{
					{Text: "  " + padRight(badge.Badge(), 4), Style: t.SpanStyle{Foreground: requestColor(theme, badge), Bold: true}},
					{Text: truncate(s.title.Peek(), 28) + "  ", Style: t.SpanStyle{Foreground: theme.Text, Bold: true}},
					{Text: s.streamLabel(), Style: t.SpanStyle{Foreground: theme.WarningText}},
				},
			})
		}
		body = append(body, t.Column{Children: rows})
	}

	if hasDirty && len(prompt.streamIDs) > 0 {
		var warn string
		if len(prompt.streamIDs) == 1 {
			label := "live stream"
			if s := a.sessionByID(prompt.streamIDs[0]); s != nil {
				label = s.streamLabel()
			}
			warn = "! An active " + label + " will be disconnected."
		} else {
			warn = fmt.Sprintf("! %d active streams will be disconnected.", len(prompt.streamIDs))
		}
		body = append(body, t.Text{
			Content: warn,
			Wrap:    t.WrapSoft,
			Style:   t.Style{ForegroundColor: theme.WarningText},
		})
	}

	discardLabel := "Discard"
	saveLabel := "Save"
	switch {
	case !hasDirty && prompt.quit && len(prompt.streamIDs) > 1:
		discardLabel = "Disconnect all"
	case !hasDirty && prompt.quit:
		discardLabel = "Disconnect & quit"
	case !hasDirty && len(prompt.streamIDs) > 1:
		discardLabel = "Disconnect all"
	case !hasDirty:
		discardLabel = "Disconnect & close"
	case len(prompt.dirtyIDs) > 1:
		discardLabel = "Discard all"
		saveLabel = "Save all"
	case prompt.quit:
		discardLabel = "Discard & quit"
		saveLabel = "Save & quit"
	}

	buttonIDs := []string{"close-cancel", "close-discard"}
	buttons := []t.Widget{
		t.Button{ID: "close-cancel", Label: "Cancel", OnPress: a.cancelClosePrompt},
		t.Button{ID: "close-discard", Label: discardLabel, Variant: t.ButtonError, OnPress: a.discardClosePrompt},
	}
	if hasDirty {
		buttonIDs = append(buttonIDs, "close-save")
		buttons = append(buttons, t.Button{ID: "close-save", Label: saveLabel, Variant: t.ButtonSuccess, OnPress: a.saveAndClosePrompt})
	}
	body = append(body, t.Row{
		Spacing:   2,
		MainAlign: t.MainAxisEnd,
		Style:     t.Style{Width: t.Flex(1)},
		Children:  buttons,
	})

	return modal{
		Visible:   o.visible,
		Title:     title,
		Width:     t.Cells(72),
		OnDismiss: a.cancelClosePrompt,
		Child: closeDialogKeys{
			app:          a,
			hasDirty:     hasDirty,
			saveLabel:    saveLabel,
			discardLabel: discardLabel,
			buttonIDs:    buttonIDs,
			focused:      ctx.FocusedSignal(),
			child: t.Column{
				Style:    t.Style{Width: t.Flex(1), ForegroundColor: theme.Text},
				Spacing:  1,
				Children: body,
			},
		},
	}
}

// closeDialogKeys adds mnemonic shortcuts and horizontal arrow focus movement
// inside the close/quit confirmation modal.
type closeDialogKeys struct {
	fillWidth
	app          *App
	hasDirty     bool
	saveLabel    string
	discardLabel string
	buttonIDs    []string
	focused      t.AnySignal[t.Focusable]
	child        t.Widget
}

func (k closeDialogKeys) moveFocus(delta int) {
	if len(k.buttonIDs) == 0 {
		return
	}
	current := ""
	if k.focused.IsValid() {
		current = focusedIDOf(k.focused.Peek())
	}
	idx := slices.Index(k.buttonIDs, current)
	if idx < 0 {
		idx = 0
	} else {
		idx = (idx + delta + len(k.buttonIDs)) % len(k.buttonIDs)
	}
	t.RequestFocus(k.buttonIDs[idx])
}

func (k closeDialogKeys) Keybinds() []t.Keybind {
	var binds []t.Keybind
	if k.hasDirty {
		binds = append(binds, t.Keybind{Key: "s", Name: k.saveLabel, Action: k.app.saveAndClosePrompt})
	}
	binds = append(binds,
		t.Keybind{Key: "d", Name: k.discardLabel, Action: k.app.discardClosePrompt},
		t.Keybind{Key: "c", Name: "Cancel", Action: k.app.cancelClosePrompt, Hidden: true},
		t.Keybind{Key: "left", Name: "Prev button", Action: func() { k.moveFocus(-1) }, Hidden: true},
		t.Keybind{Key: "h", Name: "Prev button", Action: func() { k.moveFocus(-1) }, Hidden: true},
		t.Keybind{Key: "right", Name: "Next button", Action: func() { k.moveFocus(1) }, Hidden: true},
		t.Keybind{Key: "l", Name: "Next button", Action: func() { k.moveFocus(1) }, Hidden: true},
	)
	return binds
}

func (k closeDialogKeys) Build(t.BuildContext) t.Widget {
	return t.Column{Style: t.Style{Width: t.Flex(1)}, Children: []t.Widget{k.child}}
}
