package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	t "github.com/darrenburns/terma"

	"github.com/darrenburns/posting/v3/internal/model"
)

const (
	traceHopsID        = "resp-trace-hops"
	traceScrollID      = "resp-trace-scroll"
	failedTraceBtnID   = "resp-failed-trace"
	traceNarrowWidth   = 78
	traceBodyLineLimit = 120
)

// traceInspector holds UI state for the unified Trace tab: selected hop,
// responsive split-pane state, secret reveal toggle, and failed-send drill-in.
type traceInspector struct {
	hops          *t.ListState[model.WireHop]
	hopsScroll    *t.ScrollState
	detailScroll  *t.ScrollState
	split         *t.SplitPaneState
	narrow        t.Signal[bool]
	detail        t.Signal[bool]
	revealSecrets t.Signal[bool]
	failedInspect t.Signal[bool]
}

func newTraceInspector() *traceInspector {
	return &traceInspector{
		hops:          t.NewListState[model.WireHop](nil),
		hopsScroll:    t.NewScrollState(),
		detailScroll:  t.NewScrollState(),
		split:         t.NewSplitPaneState(0.34),
		narrow:        t.NewSignal(false),
		detail:        t.NewSignal(false),
		revealSecrets: t.NewSignal(false),
		failedInspect: t.NewSignal(false),
	}
}

func (ti *traceInspector) reset() {
	ti.hops.Clear()
	ti.hopsScroll.SetOffset(0)
	ti.detailScroll.SetOffset(0)
	ti.detail.Set(false)
	ti.revealSecrets.Set(false)
	ti.failedInspect.Set(false)
}

func (ti *traceInspector) update(wire *model.WireExchange, reset bool) {
	if reset {
		ti.detail.Set(false)
		ti.revealSecrets.Set(false)
		ti.failedInspect.Set(false)
		ti.hopsScroll.SetOffset(0)
		ti.detailScroll.SetOffset(0)
	}
	if wire == nil || len(wire.Hops) == 0 {
		ti.hops.Clear()
		return
	}
	ti.hops.SetItems(wire.Hops)
	if reset || ti.hops.CursorIndex.Peek() < 0 || ti.hops.CursorIndex.Peek() >= len(wire.Hops) {
		ti.hops.SelectLast()
	}
}

func (ti *traceInspector) selectedHop(wire *model.WireExchange) (model.WireHop, bool) {
	if wire == nil || len(wire.Hops) == 0 {
		return model.WireHop{}, false
	}
	if len(wire.Hops) == 1 {
		return wire.Hops[0], true
	}
	if hop, ok := ti.hops.SelectedItem(); ok {
		return hop, true
	}
	return wire.Hops[len(wire.Hops)-1], true
}

func (s *Session) traceFocusID() string {
	if wire := s.wire.Peek(); wire != nil && len(wire.Hops) > 1 {
		if !(s.traceState.narrow.Peek() && s.traceState.detail.Peek()) {
			return traceHopsID
		}
	}
	return traceScrollID
}

// responseTrace renders the exchange timing waterfall and, when wire data is
// available for this session, the full outgoing wire inspector (with a
// responsive hop list for redirects and auth retries).
type responseTrace struct {
	fillParent
	app     *App
	session *Session
	failed  bool
}

func (r responseTrace) Build(ctx t.BuildContext) t.Widget {
	theme := ctx.Theme()
	s := r.session
	wire := s.wire.Get()
	if wire == nil || len(wire.Hops) == 0 {
		events := s.trace.Get()
		if len(events) == 0 {
			return emptyState{Title: "No trace", Lines: []string{"Timing is recorded for requests sent in this session"}}
		}
		return t.Scrollable{
			ID:                  traceScrollID,
			State:               s.traceScroll,
			Focusable:           true,
			ScrollbarFadeDelay:  scrollbarFadeDelay,
			ScrollbarTrackColor: t.RGBA(0, 0, 0, 0),
			Style:               t.Style{Width: t.Flex(1), Height: t.Flex(1)},
			Child:               t.Column{Style: t.Style{Width: t.Flex(1), Padding: inset}, Children: traceWaterfallRows(theme, events, 40)},
		}
	}

	state := s.traceState
	if len(wire.Hops) == 1 {
		return traceHopDetail{
			app:       r.app,
			session:   s,
			hop:       wire.Hops[0],
			totalHops: 1,
			failed:    r.failed,
		}
	}

	// Multi-hop exchange (redirects and/or Digest retries).
	state.hops.CursorIndex.Get()
	hop, _ := state.selectedHop(wire)
	narrow := state.narrow.Get()
	detailOnly := narrow && state.detail.Get()

	hopList := traceHopList{
		app:     r.app,
		session: s,
		hops:    wire.Hops,
		narrow:  narrow,
		failed:  r.failed,
	}
	detailView := traceHopDetail{
		app:       r.app,
		session:   s,
		hop:       hop,
		totalHops: len(wire.Hops),
		multiHop:  true,
		narrow:    narrow,
		failed:    r.failed,
	}

	var content t.Widget
	switch {
	case detailOnly:
		content = detailView
	case narrow:
		content = hopList
	default:
		content = t.SplitPane{
			ID:           "resp-trace-split",
			State:        state.split,
			First:        hopList,
			Second:       detailView,
			Orientation:  t.SplitHorizontal,
			MinPaneSize:  28,
			DisableFocus: true,
		}
	}
	return traceLayout{
		state: state,
		Column: t.Column{
			Style:    t.Style{Width: t.Flex(1), Height: t.Flex(1)},
			Children: []t.Widget{content},
		},
	}
}

// traceLayout measures the trace pane width to switch between split-pane and
// drill-down mode on narrow viewports.
type traceLayout struct {
	t.Column
	state *traceInspector
}

func (v traceLayout) Build(t.BuildContext) t.Widget { return v }
func (v traceLayout) ChildWidgets() []t.Widget      { return v.Children }
func (v traceLayout) OnLayout(_ t.BuildContext, metrics t.LayoutMetrics) {
	if narrow := metrics.Box().ContentWidth() < traceNarrowWidth; narrow != v.state.narrow.Peek() {
		t.Dispatch(func() { v.state.narrow.Set(narrow) })
	}
}

type traceHopList struct {
	fillParent
	app     *App
	session *Session
	hops    []model.WireHop
	narrow  bool
	failed  bool
}

func (l traceHopList) Keybinds() []t.Keybind {
	s := l.session
	var binds []t.Keybind
	for _, h := range l.hops {
		if h.HasSensitiveData() {
			binds = append(binds, t.Keybind{
				Key:  "ctrl+r",
				Name: secretToggleLabel(s.traceState.revealSecrets.Peek()),
				Action: func() {
					s.traceState.revealSecrets.Set(!s.traceState.revealSecrets.Peek())
				},
			})
			break
		}
	}
	if !l.narrow {
		binds = append(binds,
			t.Keybind{Key: "right", Name: "Details", Action: func() { t.RequestFocus(traceScrollID) }, Hidden: true},
			t.Keybind{Key: "l", Name: "Details", Action: func() { t.RequestFocus(traceScrollID) }, Hidden: true},
		)
	}
	if l.failed {
		binds = append(binds, t.Keybind{Key: "escape", Name: "Back to error", Action: func() {
			s.traceState.failedInspect.Set(false)
		}})
	}
	return binds
}

func (l traceHopList) Build(ctx t.BuildContext) t.Widget {
	theme := ctx.Theme()
	state := l.session.traceState
	focused := isFocusedID(ctx, traceHopsID)

	var total time.Duration
	for _, h := range l.hops {
		total += h.Duration
	}
	header := t.Text{
		Spans: []t.Span{
			{Text: fmt.Sprintf("Exchange · %d hops", len(l.hops)), Style: t.SpanStyle{Foreground: theme.Text, Bold: true}},
			{Text: " · " + model.FormatDuration(total), Style: t.SpanStyle{Foreground: theme.TextMuted}},
		},
		Style: t.Style{Width: t.Flex(1), Height: t.Cells(1), Padding: inset},
	}
	openDetail := func(model.WireHop) {
		state.detailScroll.SetOffset(0)
		if l.narrow {
			state.detail.Set(true)
		}
		t.RequestFocus(traceScrollID)
	}
	list := t.Scrollable{
		State:               state.hopsScroll,
		ScrollbarFadeDelay:  scrollbarFadeDelay,
		ScrollbarTrackColor: t.RGBA(0, 0, 0, 0),
		Style:               t.Style{Width: t.Flex(1), Height: t.Flex(1)},
		Child: t.List[model.WireHop]{
			ID:              traceHopsID,
			State:           state.hops,
			ScrollState:     state.hopsScroll,
			ActivateOnClick: l.narrow,
			OnSelect:        openDetail,
			OnCursorChange:  func(model.WireHop) { state.detailScroll.SetOffset(0) },
			RenderItem: func(hop model.WireHop, active, _ bool) t.Widget {
				return renderHopListItem(theme, hop, active, focused)
			},
			Style: t.Style{Width: t.Flex(1)},
		},
	}
	children := []t.Widget{header, list}
	if l.narrow {
		hint := "↑↓ Select hop · enter Inspect"
		if l.failed {
			hint += " · esc Back"
		}
		children = append(children, t.Text{
			Content: hint,
			Style:   t.Style{Width: t.Flex(1), Height: t.Cells(1), BackgroundColor: theme.Surface, ForegroundColor: theme.TextMuted, Padding: t.EdgeInsetsXY(1, 0)},
		})
	}
	return t.Column{
		Style:    t.Style{Width: t.Flex(1), Height: t.Flex(1)},
		Children: children,
	}
}

func renderHopListItem(theme t.ThemeData, hop model.WireHop, active, focused bool) t.Widget {
	bg := theme.Background
	primaryFg, mutedFg := theme.Text, theme.TextMuted
	methodFg := hopMethodColor(theme, hop)
	statusFg := theme.TextMuted
	statusLabel := ""
	switch {
	case hop.Error != "":
		statusLabel = "ERR"
		statusFg = theme.ErrorText
	case hop.StatusCode > 0:
		statusLabel = fmt.Sprintf("%d", hop.StatusCode)
		statusFg, _ = statusColors(theme, model.ClassifyStatus(hop.StatusCode))
	}
	if active && focused {
		bg = theme.ActiveCursor
		primaryFg, mutedFg, methodFg, statusFg = theme.SelectionText, theme.SelectionText, theme.SelectionText, theme.SelectionText
	} else if active {
		bg = theme.Surface
	}
	topSpans := []t.Span{
		{Text: fmt.Sprintf("%d ", hop.Index), Style: t.SpanStyle{Foreground: mutedFg, Background: bg}},
		{Text: hopMethodLabel(hop), Style: t.SpanStyle{Foreground: methodFg, Background: bg, Bold: true}},
	}
	if statusLabel != "" {
		topSpans = append(topSpans, t.Span{Text: " " + statusLabel, Style: t.SpanStyle{Foreground: statusFg, Background: bg}})
	}
	durText := model.FormatDuration(hop.Duration)
	line1 := t.Row{
		Style: t.Style{Width: t.Flex(1), Height: t.Cells(1), BackgroundColor: bg, Padding: inset},
		Children: []t.Widget{
			t.Text{Spans: topSpans, Style: t.Style{Width: t.Flex(1), BackgroundColor: bg}},
			t.Text{Content: durText + " ", Style: t.Style{ForegroundColor: mutedFg, BackgroundColor: bg}},
		},
	}
	target := hopShortTarget(hop)
	line2Spans := []t.Span{{Text: "  " + target, Style: t.SpanStyle{Foreground: primaryFg, Background: bg}}}
	if len(hop.Notes) > 0 || hop.Error != "" {
		markFg := theme.WarningText
		if hop.Error != "" {
			markFg = theme.ErrorText
		}
		if active && focused {
			markFg = theme.SelectionText
		}
		line2Spans = append([]t.Span{{Text: "! ", Style: t.SpanStyle{Foreground: markFg, Background: bg, Bold: true}}}, t.Span{Text: target, Style: t.SpanStyle{Foreground: mutedFg, Background: bg}})
	} else {
		line2Spans = []t.Span{{Text: "  " + target, Style: t.SpanStyle{Foreground: mutedFg, Background: bg}}}
	}
	line2 := traceElide{t.Text{Spans: line2Spans, Style: t.Style{Width: t.Flex(1), Height: t.Cells(1), BackgroundColor: bg, Padding: inset}}}
	return t.Column{
		Style:    t.Style{Width: t.Flex(1), BackgroundColor: bg},
		Children: []t.Widget{line1, line2},
	}
}

// traceElide truncates a single-line span text to the available width.
type traceElide struct{ t.Text }

func (e traceElide) Build(t.BuildContext) t.Widget { return e }
func (e traceElide) Render(ctx *t.RenderContext) {
	if ctx.Width > 0 && len(e.Spans) > 0 {
		remaining := ctx.Width
		for i := range e.Spans {
			w := ansi.StringWidth(e.Spans[i].Text)
			if w > remaining {
				e.Spans[i].Text = ansi.Truncate(e.Spans[i].Text, max(remaining, 0), "…")
				remaining = 0
			} else {
				remaining -= w
			}
		}
	}
	e.Text.Render(ctx)
}

type traceHopDetail struct {
	fillParent
	app       *App
	session   *Session
	hop       model.WireHop
	totalHops int
	multiHop  bool
	narrow    bool
	failed    bool
}

func (d traceHopDetail) Keybinds() []t.Keybind {
	s := d.session
	state := s.traceState
	var binds []t.Keybind
	if d.hop.HasSensitiveData() {
		binds = append(binds, t.Keybind{
			Key:  "ctrl+r",
			Name: secretToggleLabel(state.revealSecrets.Peek()),
			Action: func() {
				state.revealSecrets.Set(!state.revealSecrets.Peek())
			},
		})
	}
	binds = append(binds,
		t.Keybind{Key: "y", Name: "Copy URL", Action: d.copyURL},
		t.Keybind{Key: "h", Name: "Copy headers", Action: d.copyHeaders},
	)
	switch {
	case d.multiHop && d.narrow:
		binds = append(binds, t.Keybind{Key: "escape", Name: "Back to hops", Action: func() {
			state.detail.Set(false)
			t.RequestFocus(traceHopsID)
		}})
	case d.multiHop:
		binds = append(binds,
			t.Keybind{Key: "escape", Name: "Hops", Action: func() { t.RequestFocus(traceHopsID) }},
			t.Keybind{Key: "left", Name: "Hops", Action: func() { t.RequestFocus(traceHopsID) }, Hidden: true},
		)
	case d.failed:
		binds = append(binds, t.Keybind{Key: "escape", Name: "Back to error", Action: func() {
			state.failedInspect.Set(false)
		}})
	}
	return binds
}

func (d traceHopDetail) copyURL() {
	target := d.hop.URL
	if !d.session.traceState.revealSecrets.Peek() {
		target, _ = model.MaskWireURL(target)
	}
	if d.hop.RPCMethod != "" {
		target = strings.TrimSpace(target + " " + d.hop.RPCMethod)
	}
	t.SetClipboard(t.SystemClipboard, target)
	d.app.notify("Copied URL", toastSuccess)
}

func (d traceHopDetail) copyHeaders() {
	if len(d.hop.Headers) == 0 {
		d.app.notify("No outgoing headers to copy", toastWarning)
		return
	}
	reveal := d.session.traceState.revealSecrets.Peek()
	lines := make([]string, len(d.hop.Headers))
	for i, hdr := range d.hop.Headers {
		val := hdr.Value
		if !reveal {
			val, _ = model.MaskWireHeader(hdr.Name, val)
		}
		lines[i] = hdr.Name + ": " + val
	}
	t.SetClipboard(t.SystemClipboard, strings.Join(lines, "\n"))
	d.app.notify("Copied "+pluralize(len(lines), "header"), toastSuccess)
}

func (d traceHopDetail) Build(ctx t.BuildContext) t.Widget {
	theme := ctx.Theme()
	state := d.session.traceState
	reveal := state.revealSecrets.Get()
	hop := d.hop
	hasSecrets := hop.HasSensitiveData()

	var rows []t.Widget

	// 1. Hop heading (when multi-hop) + request line.
	if d.totalHops > 1 {
		rows = append(rows, t.Text{
			Spans: []t.Span{
				{Text: fmt.Sprintf("Hop %d of %d", hop.Index, d.totalHops), Style: t.SpanStyle{Foreground: theme.AccentText, Bold: true}},
				{Text: " · " + hopKindLabel(hop.Kind), Style: t.SpanStyle{Foreground: theme.TextMuted}},
			},
		})
	}
	displayURL := hop.URL
	if !reveal {
		displayURL, _ = model.MaskWireURL(displayURL)
	}
	reqSpans := []t.Span{
		{Text: hopMethodLabel(hop) + " ", Style: t.SpanStyle{Foreground: hopMethodColor(theme, hop), Bold: true}},
	}
	if hop.RPCMethod != "" {
		reqSpans = append(reqSpans,
			t.Span{Text: hop.RPCMethod + " ", Style: t.SpanStyle{Foreground: theme.Text, Bold: true}},
			t.Span{Text: displayURL, Style: t.SpanStyle{Foreground: theme.TextMuted}},
		)
	} else {
		reqSpans = append(reqSpans, t.Span{Text: displayURL, Style: t.SpanStyle{Foreground: theme.Text, Bold: true}})
	}
	if hop.Proto != "" {
		reqSpans = append(reqSpans, t.Span{Text: "  " + hop.Proto, Style: t.SpanStyle{Foreground: theme.TextMuted}})
	}
	rows = append(rows, t.Text{Spans: reqSpans, Wrap: t.WrapSoft, Style: t.Style{Width: t.Flex(1)}})

	// 2. Outcome & connection metadata line.
	var metaSpans []t.Span
	addMeta := func(text string, fg t.Color, bold bool) {
		if len(metaSpans) > 0 {
			metaSpans = append(metaSpans, t.Span{Text: " · ", Style: t.SpanStyle{Foreground: theme.TextMuted}})
		}
		metaSpans = append(metaSpans, t.Span{Text: text, Style: t.SpanStyle{Foreground: fg, Bold: bold}})
	}
	if hop.StatusCode > 0 {
		fg, _ := statusColors(theme, model.ClassifyStatus(hop.StatusCode))
		status := fmt.Sprintf("%d", hop.StatusCode)
		if hop.Reason != "" {
			status += " " + hop.Reason
		}
		addMeta(status, fg, true)
	} else if hop.Error != "" {
		addMeta("Failed", theme.ErrorText, true)
	}
	if hop.RemoteAddr != "" {
		label := hop.RemoteAddr
		if hop.ReusedConn {
			label += " (reused)"
		}
		addMeta(label, theme.TextMuted, false)
	}
	if hop.TLS != "" {
		addMeta(hop.TLS, theme.TextMuted, false)
	}
	if hop.Authority != "" {
		key := "Host: "
		if hop.Proto == "gRPC" {
			key = ":authority: "
		}
		addMeta(key+hop.Authority, theme.TextMuted, false)
	}
	if hop.Duration > 0 {
		addMeta(model.FormatDuration(hop.Duration), theme.TextMuted, false)
	}
	if len(metaSpans) > 0 {
		rows = append(rows, t.Text{Spans: metaSpans, Wrap: t.WrapSoft, Style: t.Style{Width: t.Flex(1)}})
	}
	if hop.Location != "" {
		rows = append(rows, t.Text{
			Spans: []t.Span{
				{Text: "→ Location: ", Style: t.SpanStyle{Foreground: theme.TextMuted}},
				{Text: hop.Location, Style: t.SpanStyle{Foreground: theme.Text}},
			},
			Wrap:  t.WrapSoft,
			Style: t.Style{Width: t.Flex(1)},
		})
	}
	if len(hop.SetCookies) > 0 {
		rows = append(rows, t.Text{
			Spans: []t.Span{
				{Text: "Set-Cookie received: ", Style: t.SpanStyle{Foreground: theme.TextMuted}},
				{Text: strings.Join(hop.SetCookies, ", "), Style: t.SpanStyle{Foreground: theme.InfoText}},
			},
			Wrap:  t.WrapSoft,
			Style: t.Style{Width: t.Flex(1)},
		})
	}

	// 3. Diagnostic notes & error.
	for _, note := range hop.Notes {
		rows = append(rows, t.Text{
			Spans: []t.Span{
				{Text: "! ", Style: t.SpanStyle{Foreground: theme.WarningText, Bold: true}},
				{Text: note, Style: t.SpanStyle{Foreground: theme.WarningText}},
			},
			Wrap:  t.WrapSoft,
			Style: t.Style{Width: t.Flex(1)},
		})
	}
	if hop.Error != "" {
		rows = append(rows, t.Text{
			Spans: []t.Span{
				{Text: "! ", Style: t.SpanStyle{Foreground: theme.ErrorText, Bold: true}},
				{Text: hop.Error, Style: t.SpanStyle{Foreground: theme.ErrorText}},
			},
			Wrap:  t.WrapSoft,
			Style: t.Style{Width: t.Flex(1)},
		})
	}

	// 4. Per-hop timing waterfall.
	if len(hop.Trace) > 0 {
		barWidth := 40
		if d.multiHop && !d.narrow {
			barWidth = 26
		}
		rows = append(rows, traceSectionHeading(theme, "Timing", ""))
		rows = append(rows, traceWaterfallRows(theme, hop.Trace, barWidth)...)
	}

	// 5. Outgoing headers / metadata.
	hdrHeading := fmt.Sprintf("Sent headers (%d)", len(hop.Headers))
	if hop.Proto == "gRPC" {
		hdrHeading = fmt.Sprintf("Outgoing metadata (%d)", len(hop.Headers))
	}
	hdrSubtitle := ""
	if hasSecrets {
		hdrSubtitle = "secrets masked"
		if reveal {
			hdrSubtitle = "secrets visible"
		}
	}
	rows = append(rows, traceSectionHeading(theme, hdrHeading, hdrSubtitle))
	if len(hop.Headers) == 0 {
		rows = append(rows, t.Text{Content: "None", Style: t.Style{ForegroundColor: theme.TextMuted, Italic: true}})
	} else {
		nameWidth := 10
		for _, hdr := range hop.Headers {
			nameWidth = max(nameWidth, utf8.RuneCountInString(hdr.Name))
		}
		nameWidth = min(nameWidth, 28) + 2
		for _, hdr := range hop.Headers {
			val := hdr.Value
			valFg := theme.Text
			if !reveal {
				if masked, sensitive := model.MaskWireHeader(hdr.Name, val); sensitive {
					val = masked
					valFg = theme.TextMuted
				}
			}
			spans := []t.Span{
				{Text: padRight(hdr.Name, nameWidth), Style: t.SpanStyle{Foreground: theme.PrimaryText, Bold: true}},
				{Text: val, Style: t.SpanStyle{Foreground: valFg}},
			}
			if hdr.Source != "" {
				spans = append(spans, t.Span{Text: "  [" + string(hdr.Source) + "]", Style: t.SpanStyle{Foreground: headerSourceColor(theme, hdr.Source)}})
			}
			rows = append(rows, t.Text{Spans: spans, Wrap: t.WrapSoft, Style: t.Style{Width: t.Flex(1)}})
		}
	}

	// 6. Outgoing body / payload.
	if hop.Body != nil {
		rows = append(rows, traceBodySection(theme, hop.Body, hop.Proto == "gRPC", d.session.prettifyJSON)...)
	}

	scroll := t.Scrollable{
		ID:                  traceScrollID,
		State:               state.detailScroll,
		Focusable:           true,
		ScrollbarFadeDelay:  scrollbarFadeDelay,
		ScrollbarTrackColor: t.RGBA(0, 0, 0, 0),
		Style:               t.Style{Width: t.Flex(1), Height: t.Flex(1)},
		Child:               t.Column{Style: t.Style{Width: t.Flex(1), Padding: inset}, Children: rows},
	}

	// Bottom status / action bar.
	var hints []string
	if d.multiHop && d.narrow {
		hints = append(hints, "esc Back to hops")
	} else if d.failed {
		hints = append(hints, "esc Back to error")
	}
	hints = append(hints, "y Copy URL", "h Copy headers")
	barChildren := []t.Widget{
		t.Text{Content: strings.Join(hints, " · "), Style: t.Style{Width: t.Flex(1), ForegroundColor: theme.TextMuted}},
	}
	if hasSecrets {
		label := "ctrl+r Reveal secrets"
		fg := theme.AccentText
		if reveal {
			label = "ctrl+r Hide secrets"
			fg = theme.WarningText
		}
		barChildren = append(barChildren, t.Text{
			Content: label,
			Style:   t.Style{ForegroundColor: fg},
			Click:   func(t.MouseEvent) { state.revealSecrets.Set(!state.revealSecrets.Peek()) },
		})
	}
	bar := t.Row{
		Style:    t.Style{Width: t.Flex(1), Height: t.Cells(1), BackgroundColor: theme.Surface, Padding: t.EdgeInsetsXY(1, 0)},
		Spacing:  2,
		Children: barChildren,
	}
	return t.Column{
		Style:    t.Style{Width: t.Flex(1), Height: t.Flex(1)},
		Children: []t.Widget{scroll, bar},
	}
}

func traceSectionHeading(theme t.ThemeData, title, subtitle string) t.Widget {
	spans := []t.Span{{Text: title, Style: t.SpanStyle{Foreground: theme.Text, Bold: true}}}
	if subtitle != "" {
		spans = append(spans, t.Span{Text: "  " + subtitle, Style: t.SpanStyle{Foreground: theme.TextMuted, Italic: true}})
	}
	return t.Text{
		Spans: spans,
		Style: t.Style{Width: t.Flex(1), Margin: t.EdgeInsets{Top: 1}},
	}
}

func traceBodySection(theme t.ThemeData, body *model.WireBody, isGRPC, prettify bool) []t.Widget {
	heading := "Sent body"
	var parts []string
	if isGRPC {
		heading = "Sent message"
		if body.Bytes > 0 {
			parts = append(parts, model.FormatBytes(int(body.Bytes))+" protobuf")
		}
	} else {
		if body.ContentType != "" {
			if body.Type == model.BodyMultipart {
				parts = append(parts, "multipart/form-data", pluralize(len(body.Parts), "part"))
			} else {
				parts = append(parts, body.ContentType)
			}
		}
		if body.Bytes > 0 {
			parts = append(parts, model.FormatBytes(int(body.Bytes)))
		}
	}
	rows := []t.Widget{traceSectionHeading(theme, heading, strings.Join(parts, " · "))}

	switch body.Type {
	case model.BodyFile:
		rows = append(rows, t.Text{
			Spans: []t.Span{
				{Text: "File: ", Style: t.SpanStyle{Foreground: theme.TextMuted}},
				{Text: body.File, Style: t.SpanStyle{Foreground: theme.Text}},
				{Text: " (streamed from disk)", Style: t.SpanStyle{Foreground: theme.TextMuted, Italic: true}},
			},
			Wrap:  t.WrapSoft,
			Style: t.Style{Width: t.Flex(1)},
		})
	case model.BodyMultipart:
		if body.Boundary != "" {
			rows = append(rows, t.Text{Content: "boundary=" + body.Boundary, Style: t.Style{ForegroundColor: theme.TextMuted}})
		}
		for _, p := range body.Parts {
			meta := []string{model.FormatBytes(int(p.Size))}
			if p.Filename != "" {
				meta = append([]string{p.Filename}, meta...)
			}
			if p.ContentType != "" {
				meta = append(meta, p.ContentType)
			}
			spans := []t.Span{
				{Text: p.Name, Style: t.SpanStyle{Foreground: theme.PrimaryText, Bold: true}},
				{Text: "  (" + strings.Join(meta, " · ") + ")", Style: t.SpanStyle{Foreground: theme.TextMuted}},
			}
			if p.File == "" && p.Value != "" {
				preview := strings.Join(strings.Fields(p.Value), " ")
				if utf8.RuneCountInString(preview) > 120 {
					preview = truncate(preview, 120)
				}
				spans = append(spans, t.Span{Text: "  " + preview, Style: t.SpanStyle{Foreground: theme.Text}})
			}
			rows = append(rows, t.Text{Spans: spans, Wrap: t.WrapSoft, Style: t.Style{Width: t.Flex(1)}})
		}
	default:
		text := body.Text
		if prettify && strings.Contains(strings.ToLower(body.ContentType), "json") && len(text) > 0 {
			var indented bytes.Buffer
			if json.Indent(&indented, []byte(text), "", "  ") == nil {
				text = indented.String()
			}
		}
		if text == "" {
			rows = append(rows, t.Text{Content: "(empty)", Style: t.Style{ForegroundColor: theme.TextMuted, Italic: true}})
			return rows
		}
		lines := strings.Split(text, "\n")
		clipped := false
		if len(lines) > traceBodyLineLimit {
			lines = lines[:traceBodyLineLimit]
			clipped = true
		}
		for _, line := range lines {
			rows = append(rows, t.Text{Content: line, Wrap: t.WrapSoft, Style: t.Style{Width: t.Flex(1), ForegroundColor: theme.Text}})
		}
		if body.Truncated || clipped {
			rows = append(rows, t.Text{
				Content: "… preview truncated",
				Style:   t.Style{ForegroundColor: theme.TextMuted, Italic: true},
			})
		}
	}
	return rows
}

func traceWaterfallRows(theme t.ThemeData, events []model.TraceEvent, barWidth int) []t.Widget {
	var total time.Duration
	for _, e := range events {
		total += e.Duration
	}
	rows := make([]t.Widget, 0, len(events)+1)
	var offset time.Duration
	for _, e := range events {
		start, width := 0, 0
		if total > 0 {
			start = int(float64(offset) / float64(total) * float64(barWidth))
			width = max(1, int(float64(e.Duration)/float64(total)*float64(barWidth)))
		}
		color := theme.Success
		label := model.FormatDuration(e.Duration)
		switch e.State {
		case model.TraceFailed:
			color, label = theme.Error, "failed"
		case model.TraceStarted:
			color, label = theme.Warning, "waiting"
		case model.TraceSkipped:
			width, label = 0, "skipped"
		}
		// Durations come before the bar so they stay visible in narrow panels.
		rows = append(rows, t.Text{Spans: []t.Span{
			{Text: padRight(e.Stage.String(), 18), Style: t.SpanStyle{Foreground: theme.Text}},
			{Text: padLeft(label, 10) + "  ", Style: t.SpanStyle{Foreground: theme.TextMuted}},
			{Text: strings.Repeat(" ", start)},
			{Text: strings.Repeat("━", width), Style: t.SpanStyle{Foreground: color}},
		}})
		offset += e.Duration
	}
	rows = append(rows, t.Text{Spans: []t.Span{
		{Text: padRight("total", 18), Style: t.SpanStyle{Foreground: theme.Text, Bold: true}},
		{Text: padLeft(model.FormatDuration(total), 10), Style: t.SpanStyle{Foreground: theme.Text, Bold: true}},
	}})
	return rows
}

func headerSourceColor(theme t.ThemeData, source model.HeaderSource) t.Color {
	switch source {
	case model.HeaderSourceAuth:
		return theme.WarningText
	case model.HeaderSourceCookie:
		return theme.InfoText
	case model.HeaderSourceUser:
		return theme.AccentText
	default:
		return theme.TextMuted
	}
}

func hopMethodLabel(hop model.WireHop) string {
	if hop.Proto == "gRPC" {
		return "RPC"
	}
	if hop.Method == "" {
		return "REQ"
	}
	return string(hop.Method)
}

func hopMethodColor(theme t.ThemeData, hop model.WireHop) t.Color {
	if hop.Proto == "gRPC" {
		return grpcColor(theme)
	}
	return methodColor(theme, hop.Method)
}

func hopKindLabel(kind model.WireHopKind) string {
	switch kind {
	case model.WireHopRedirect:
		return "redirect"
	case model.WireHopDigestRetry:
		return "digest retry"
	case model.WireHopWSUpgrade:
		return "websocket upgrade"
	case model.WireHopGRPCCall:
		return "gRPC call"
	default:
		return "initial request"
	}
}

func hopShortTarget(hop model.WireHop) string {
	if hop.RPCMethod != "" {
		return hop.RPCMethod
	}
	u, err := url.Parse(hop.URL)
	if err != nil {
		return hop.URL
	}
	path := u.Path
	if path == "" {
		path = "/"
	}
	if u.Host != "" {
		return u.Host + path
	}
	return path
}

func secretToggleLabel(revealed bool) string {
	if revealed {
		return "Hide secrets"
	}
	return "Reveal secrets"
}

// failedTraceBanner sits above the Trace view when inspecting a failed send.
type failedTraceBanner struct {
	fillWidth
	session *Session
	message string
}

func (b failedTraceBanner) Build(ctx t.BuildContext) t.Widget {
	theme := ctx.Theme()
	return t.Row{
		Style:   t.Style{Width: t.Flex(1), Height: t.Cells(1), Padding: inset},
		Spacing: 1,
		Children: []t.Widget{
			t.Text{Content: " FAILED ", Style: t.Style{ForegroundColor: theme.ErrorText, BackgroundColor: theme.ErrorBg, Bold: true}},
			traceElide{t.Text{Spans: []t.Span{{Text: b.message, Style: t.SpanStyle{Foreground: theme.ErrorText}}}, Style: t.Style{Width: t.Flex(1)}}},
			t.Text{
				Content: "esc back",
				Style:   t.Style{ForegroundColor: theme.TextMuted},
				Click:   func(t.MouseEvent) { b.session.traceState.failedInspect.Set(false) },
			},
		},
	}
}
