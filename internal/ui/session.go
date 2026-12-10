package ui

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	t "github.com/darrenburns/terma"

	"github.com/darrenburns/posting/v3/internal/client"
	"github.com/darrenburns/posting/v3/internal/model"
)

// exchangePhase is where a session's current send is up to.
type exchangePhase int

const (
	exchangeIdle exchangePhase = iota
	exchangeSending
	exchangeDone
	exchangeFailed
	exchangeCancelled
)

// streamPhase is where a gRPC stream opened with ctrl+o is up to. Its call
// keeps the sending side open until the user ends it.
type streamPhase int

const (
	streamNone streamPhase = iota
	// streamStarting is before the call starts, when it can't take messages.
	streamStarting
	// streamOpen takes messages: sending puts the editor's message on it.
	streamOpen
	// streamEnded takes no more messages, because the user ended it or the
	// method's client doesn't stream, and waits for the server to end the
	// call.
	streamEnded
)

// Session is one open request tab: the editor state for the request plus the
// state of its most recent exchange. All mutation happens on the UI goroutine.
//
// Snapshot and Load are the only bridge between the editor widgets and
// model.Request, so the rest of the app (and any future HTTP client) only
// ever deals in plain model values.
type Session struct {
	id int

	// Request editing state. kind is the kind of request being edited;
	// method is only used while that is HTTP.
	kind              t.Signal[model.KindID]
	method            t.Signal[model.Method]
	url               *t.TextInputState
	urlHistory        urlHistory
	headers           *kvEditor
	query             *kvEditor
	pathParams        *kvEditor
	form              *kvEditor
	multipart         *multipartEditor
	upload            *uploadPath
	uploadType        *t.TextInputState
	uploadTypeVars    *completion
	uploadScroll      *formScroll
	uploadProgress    t.Signal[uploadProgress]
	bodyType          t.Signal[model.BodyType]
	contentType       t.Signal[string]
	body              *t.TextAreaState
	bodyScroll        *t.ScrollState
	descriptionScroll *t.ScrollState
	authType          t.Signal[model.AuthType]
	username          *t.TextInputState
	password          *t.TextInputState
	token             *t.TextInputState
	oauth             *oauthForm
	name              *t.TextInputState
	description       *t.TextAreaState
	file              t.Signal[string]
	// scripts aren't edited in Posting 3, but are kept so saving a
	// Posting 2 request doesn't drop them.
	scripts       model.Scripts
	variableScope *model.VariableScope
	captures      map[string]string
	// payloads edit the payload of each kind that has one, for the
	// session's whole life, so switching kinds loses nothing.
	payloads   map[model.KindID]payloadEditor
	follow     *t.CheckboxState
	verifySSL  *t.CheckboxState
	cookies    *t.CheckboxState
	substitute *t.CheckboxState
	proxy      *t.TextInputState
	timeout    *t.TextInputState

	// Variable completion for the fields that aren't key/value rows.
	urlVars, usernameVars, passwordVars, tokenVars, proxyVars, bodyVars *completion

	// title mirrors the name/URL for the tab strip.
	title t.Signal[string]
	// dirty is true when the request differs from what was last loaded/saved.
	dirty t.Signal[bool]
	// baseline is the canonical request state last loaded or saved. Nil means
	// the tab has no saved/loaded baseline (e.g. its backing file was deleted),
	// so it stays dirty until saved.
	baseline *model.Request
	// preview marks the preview tab: the one tab that requests opened from
	// the sidebar load into, replacing each other, until the user commits to
	// it by editing, sending or saving it or asking to keep it (see
	// App.openRequest). A preview tab never has unsaved changes.
	preview t.Signal[bool]

	requestTab  t.Signal[string]
	responseTab t.Signal[string]
	// Tab strips scroll sideways in panels too narrow for all their tabs.
	requestTabView  *tabView
	responseTabView *tabView
	// Where tabs too long for a short panel are scrolled to.
	authScroll    *formScroll
	optionsScroll *formScroll
	traceScroll   *t.ScrollState

	// Exchange state.
	phase      t.Signal[exchangePhase]
	err        t.AnySignal[error]
	trace      t.AnySignal[[]model.TraceEvent]
	wire       t.AnySignal[*model.WireExchange]
	traceState *traceInspector
	response   t.AnySignal[*model.Response]
	// sent is the request the shown response answers, and responseStatus
	// how the response reads for it (see model.StatusOf). The status is read
	// once, when the response is shown, since a GraphQL status parses the
	// whole body.
	sent           model.Request
	responseStatus model.Status
	// fromHistory is set when the response was loaded from history rather than sent.
	fromHistory t.AnySignal[*model.HistoryEntry]
	messages    *messageLog
	// responseBody holds the formatted response body for the read-only viewer.
	responseBody               *t.TextAreaState
	responseBodyScroll         *t.ScrollState
	responseBodyViewportHeight int
	responseBodyViewportCursor int
	responseBodyHighlights     bodyHighlightCache
	responseBodyLines          bodyLineIndex
	responseSearch             *t.TextInputState
	responseSearchOpen         t.Signal[bool]
	responseImage              t.AnySignal[*imagePreview]
	responseAsText             t.Signal[bool]
	responseJSON               t.AnySignal[*t.JSONViewerState]
	responseJSONTree           t.Signal[bool]
	responseJSONQuery          *t.TextInputState
	responseJSONError          t.Signal[string]
	// responseVisual is the body viewer's visual mode, where moving selects.
	responseVisual        t.Signal[bool]
	responseHeaders       *t.TableState[model.Header]
	responseHeadersScroll *t.ScrollState
	responseCookies       *t.TableState[model.Cookie]
	responseCookiesScroll *t.ScrollState
	// responseTrailers are a gRPC response's trailers.
	responseTrailers       *t.TableState[model.Header]
	responseTrailersScroll *t.ScrollState
	spinner                *t.SpinnerState
	streamShimmer          *t.ShimmerState
	generation             uint64
	cancel                 context.CancelFunc
	// live is set once the exchange in flight has shown part of its response.
	live bool
	// stream is the open stream of the exchange in flight, if it has one.
	stream    *client.Stream
	socket    *client.Socket
	streaming t.Signal[streamPhase]
	// dispatch schedules exchange updates on the UI goroutine.
	dispatch func(func())
	// settled run once the exchange in flight ends, however it ends.
	settled []func()

	// prettifyJSON indents JSON response bodies.
	prettifyJSON bool

	// syncing suppresses URL<->query feedback loops.
	syncing bool
}

func newSession(id int, req model.Request) *Session {
	s := &Session{
		id:                id,
		kind:              t.NewSignal(model.KindHTTP),
		method:            t.NewSignal(model.MethodGet),
		url:               t.NewTextInputState(""),
		headers:           newKVEditor(fmt.Sprintf("req-headers-%d", id), false, headerSuggestions()),
		query:             newKVEditor(fmt.Sprintf("req-query-%d", id), false, nil),
		pathParams:        newKVEditor(fmt.Sprintf("req-path-%d", id), true, nil),
		form:              newKVEditor(fmt.Sprintf("req-form-%d", id), false, nil),
		multipart:         newMultipartEditor(),
		upload:            newUploadPath(""),
		uploadType:        t.NewTextInputState(""),
		uploadTypeVars:    newCompletion(),
		uploadScroll:      newFormScroll(),
		uploadProgress:    t.NewSignal(uploadProgress{}),
		bodyType:          t.NewSignal(model.BodyNone),
		contentType:       t.NewSignal("application/json"),
		body:              t.NewTextAreaState(""),
		bodyScroll:        t.NewScrollState(),
		descriptionScroll: t.NewScrollState(),
		authType:          t.NewSignal(model.AuthNone),
		username:          t.NewTextInputState(""),
		password:          t.NewTextInputState(""),
		token:             t.NewTextInputState(""),
		oauth:             newOAuthForm(),
		name:              t.NewTextInputState(""),
		description:       t.NewTextAreaState(""),
		file:              t.NewSignal(""),
		follow:            t.NewCheckboxState(true),
		verifySSL:         t.NewCheckboxState(true),
		cookies:           t.NewCheckboxState(true),
		substitute:        t.NewCheckboxState(true),
		proxy:             t.NewTextInputState(""),
		timeout:           t.NewTextInputState("5.0"),
		title:             t.NewSignal("Untitled"),
		dirty:             t.NewSignal(false),
		preview:           t.NewSignal(false),
		requestTab:        t.NewSignal("headers"),
		responseTab:       t.NewSignal("body"),

		requestTabView:  newTabView(),
		responseTabView: newTabView(),

		authScroll:    newFormScroll(),
		optionsScroll: newFormScroll(),
		traceScroll:   t.NewScrollState(),

		phase:                  t.NewSignal(exchangeIdle),
		streaming:              t.NewSignal(streamNone),
		err:                    t.NewAnySignal[error](nil),
		trace:                  t.NewAnySignal[[]model.TraceEvent](nil),
		wire:                   t.NewAnySignal[*model.WireExchange](nil),
		traceState:             newTraceInspector(),
		response:               t.NewAnySignal[*model.Response](nil),
		fromHistory:            t.NewAnySignal[*model.HistoryEntry](nil),
		messages:               newMessageLog(),
		responseBody:           t.NewTextAreaState(""),
		responseBodyScroll:     t.NewScrollState(),
		responseSearch:         t.NewTextInputState(""),
		responseSearchOpen:     t.NewSignal(false),
		responseImage:          t.NewAnySignal[*imagePreview](nil),
		responseAsText:         t.NewSignal(false),
		responseJSON:           t.NewAnySignal[*t.JSONViewerState](nil),
		responseJSONTree:       t.NewSignal(false),
		responseJSONQuery:      t.NewTextInputState(""),
		responseJSONError:      t.NewSignal(""),
		responseVisual:         t.NewSignal(false),
		responseHeaders:        t.NewTableState[model.Header](nil),
		responseHeadersScroll:  t.NewScrollState(),
		responseCookies:        t.NewTableState[model.Cookie](nil),
		responseCookiesScroll:  t.NewScrollState(),
		responseTrailers:       t.NewTableState[model.Header](nil),
		responseTrailersScroll: t.NewScrollState(),
		spinner:                t.NewSpinnerState(t.SpinnerDots),
		streamShimmer:          t.NewShimmerState(2 * time.Second),
		dispatch:               t.Dispatch,
	}
	s.urlVars, s.usernameVars, s.passwordVars = newCompletion(), newCompletion(), newCompletion()
	s.tokenVars, s.proxyVars, s.bodyVars = newCompletion(), newCompletion(), newCompletion()
	s.responseBody.ReadOnly.Set(true)
	s.query.onChange = s.queryEdited
	s.headers.onChange = s.touch
	s.pathParams.onChange = s.touch
	s.form.onChange = s.touch
	toTabs := func() { t.RequestFocus(requestTabsID) }
	s.headers.onLeaveTop, s.query.onLeaveTop, s.pathParams.onLeaveTop = toTabs, toTabs, toTabs
	s.form.onLeaveTop = func() { t.RequestFocus("req-body-type") }
	s.payloads = map[model.KindID]payloadEditor{}
	for id, view := range kindViews {
		if view.newEditor != nil {
			s.payloads[id] = view.newEditor(s)
		}
	}
	s.Load(req)
	return s
}

// Snapshot returns the request as currently edited.
func (s *Session) Snapshot() model.Request {
	timeout, err := strconv.ParseFloat(strings.TrimSpace(s.timeout.GetText()), 64)
	if err != nil || timeout <= 0 {
		timeout = model.DefaultOptions().TimeoutSeconds
	}
	req := model.Request{
		Name:        strings.TrimSpace(s.name.GetText()),
		Description: s.description.GetText(),
		Method:      s.method.Peek(),
		URL:         s.url.GetText(),
		Headers:     s.headers.Values(),
		Query:       s.query.Values(),
		PathParams:  s.pathParams.Values(),
		Body: model.Body{
			Type:        s.bodyType.Peek(),
			Raw:         s.body.GetText(),
			ContentType: s.contentType.Peek(),
			Form:        s.form.Values(),
			Multipart:   s.multipart.values(),
			File:        s.upload.text.GetText(),
		},
		Auth: model.Auth{
			Type:     s.authType.Peek(),
			Username: s.username.GetText(),
			Password: s.password.GetText(),
			Token:    s.token.GetText(),
		},
		Options: model.Options{
			FollowRedirects:         s.follow.IsChecked(),
			VerifySSL:               s.verifySSL.IsChecked(),
			AttachCookies:           s.cookies.IsChecked(),
			SubstituteBodyVariables: s.substitute.IsChecked(),
			ProxyURL:                s.proxy.GetText(),
			TimeoutSeconds:          timeout,
		},
		Scripts:       s.scripts,
		VariableScope: s.variableScope.Clone(),
		Captures:      maps.Clone(s.captures),
		File:          s.file.Peek(),
	}
	if req.Body.Type == model.BodyMultipart {
		req.Body.ContentType = ""
	}
	if req.Body.Type == model.BodyFile {
		req.Body.ContentType = s.uploadType.GetText()
	}
	if req.Auth.Type == model.AuthOAuth2 {
		req.Auth.OAuth2 = s.oauth.snapshot()
	}
	if e := s.payloads[s.kind.Peek()]; e != nil {
		req.Payload = e.payload()
	}
	return model.Normalize(req)
}

// Load replaces the editor contents with req.
func (s *Session) Load(req model.Request) {
	req = req.Clone()
	s.syncing = true
	defer func() { s.syncing = false }()

	if req.Method == "" {
		req.Method = model.MethodGet
	}
	s.setKind(req.Kind().ID)
	for _, e := range s.payloads {
		e.load(req)
	}
	s.method.Set(req.Method)
	s.headers.Load(req.Headers)
	s.query.Load(req.Query)
	base, _, _ := strings.Cut(req.URL, "#")
	_, query, _ := strings.Cut(base, "?")
	// An empty URL query falls back to saved rows, as model.Resolve does.
	if query == "" && len(req.Query) > 0 {
		s.url.SetText(s.urlWithQuery(req.URL))
		s.url.CursorEnd()
	} else {
		s.url.SetText(req.URL)
	}
	if query != "" {
		s.syncQueryFromURL()
	}
	s.pathParams.Load(req.PathParams)
	s.syncPathParams()
	s.form.Load(req.Body.Form)
	s.multipart.load(req.Body.Multipart)
	s.upload = newUploadPath(req.Body.File)
	s.uploadType.SetText("")
	if req.Body.Type == model.BodyFile {
		s.uploadType.SetText(req.Body.ContentType)
	}
	bodyType := req.Body.Type
	if bodyType == "" {
		bodyType = model.BodyNone
	}
	s.bodyType.Set(bodyType)
	if req.Body.ContentType != "" && req.Body.Type != model.BodyFile {
		s.contentType.Set(req.Body.ContentType)
	}
	s.body.SetText(req.Body.Raw)
	authType := req.Auth.Type
	if authType == "" {
		authType = model.AuthNone
	}
	s.authType.Set(authType)
	s.username.SetText(req.Auth.Username)
	s.password.SetText(req.Auth.Password)
	s.token.SetText(req.Auth.Token)
	s.oauth.load(req.Auth.OAuth2)
	s.name.SetText(req.Name)
	s.description.SetText(req.Description)
	s.file.Set(req.File)
	s.scripts = req.Scripts
	s.variableScope = req.VariableScope.Clone()
	s.captures = req.Captures
	s.follow.SetChecked(req.Options.FollowRedirects)
	s.verifySSL.SetChecked(req.Options.VerifySSL)
	s.cookies.SetChecked(req.Options.AttachCookies)
	s.substitute.SetChecked(req.Options.SubstituteBodyVariables)
	s.proxy.SetText(req.Options.ProxyURL)
	s.timeout.SetText(strconv.FormatFloat(req.Options.TimeoutSeconds, 'f', -1, 64))
	s.title.Set(req.DisplayName())
	s.recordBaseline()
	// Show a newly loaded body from its start. (Unfocused inputs already
	// show the start of their text.)
	s.body.ClearSelection()
	s.description.ClearSelection()
	s.body.CursorIndex.Set(0)
	s.description.CursorIndex.Set(0)
	s.bodyScroll.SetOffset(0)
	s.descriptionScroll.SetOffset(0)
	s.resetURLHistory()
}

// setKind changes the kind of request the session edits. The kind's first
// tab is selected, so its own editor is what shows. The auth type becomes
// the one Snapshot sends, so auth the kind can't send, such as digest for
// gRPC, isn't left showing.
func (s *Session) setKind(id model.KindID) {
	if s.kind.Peek() == id {
		return
	}
	s.kind.Set(id)
	s.authType.Set(s.Snapshot().Auth.Type)
	s.requestTab.Set(s.requestTabList()[0].key)
}

// touch refreshes dirty state against the baseline and updates the tab title.
func (s *Session) touch() {
	if s.syncing {
		return
	}
	s.recomputeDirty()
	titled := model.Request{Name: strings.TrimSpace(s.name.GetText()), URL: s.url.GetText()}
	if e := s.payloads[s.kind.Peek()]; e != nil {
		titled.Payload = e.payload()
	}
	s.title.Set(titled.DisplayName())
}

// recordBaseline records the session's current edited state as clean.
func (s *Session) recordBaseline() {
	b := s.Snapshot()
	s.baseline = &b
	s.dirty.Set(false)
}

// recomputeDirty updates dirty by comparing the current request against baseline.
// An edited tab stops being the preview so opening another request can't replace it.
func (s *Session) recomputeDirty() bool {
	dirty := s.baseline == nil || !requestsEqual(*s.baseline, s.Snapshot())
	s.dirty.Set(dirty)
	if dirty {
		s.preview.Set(false)
	}
	return dirty
}

// savedAs records that the request was saved as req: under its name,
// description and file.
func (s *Session) savedAs(req model.Request) {
	s.syncing = true
	s.name.ReplaceText(req.Name, s.name.CursorIndex.Peek())
	s.description.ReplaceText(req.Description, s.description.CursorIndex.Peek())
	s.file.Set(req.File)
	s.syncing = false
	s.title.Set(req.DisplayName())
	s.recordBaseline()
	s.preview.Set(false)
}

// markEdited forces the session dirty without a clean baseline (for example
// when its file on disk is deleted). An edited tab stops being the preview.
func (s *Session) markEdited() {
	s.baseline = nil
	s.dirty.Set(true)
	s.preview.Set(false)
}

// requestsEqual reports whether two normalized snapshots represent the same
// request state. File is ignored; query-bearing URLs compare their base+fragment
// since enabled parameters live in Query.
func requestsEqual(a, b model.Request) bool {
	if a.Name != b.Name || a.Description != b.Description || a.Method != b.Method {
		return false
	}
	if comparableURL(a) != comparableURL(b) {
		return false
	}
	if !slices.Equal(a.Headers, b.Headers) || !slices.Equal(a.Query, b.Query) || !slices.Equal(a.PathParams, b.PathParams) {
		return false
	}
	if !bodiesEqual(a.Body, b.Body) || !authEqual(a.Auth, b.Auth) {
		return false
	}
	if a.Options != b.Options || a.Scripts != b.Scripts || !maps.Equal(a.Captures, b.Captures) {
		return false
	}
	if !variableScopesEqual(a.VariableScope, b.VariableScope) {
		return false
	}
	return payloadsEqual(a.Payload, b.Payload)
}

func comparableURL(r model.Request) string {
	if len(r.Query) == 0 {
		return r.URL
	}
	base, fragment, hasFragment := strings.Cut(r.URL, "#")
	base, _, _ = strings.Cut(base, "?")
	if hasFragment {
		return base + "#" + fragment
	}
	return base
}

func bodiesEqual(a, b model.Body) bool {
	if a.Type != b.Type || a.Raw != b.Raw {
		return false
	}
	switch a.Type {
	case model.BodyRaw:
		return a.ContentType == b.ContentType
	case model.BodyForm:
		return slices.Equal(a.Form, b.Form)
	case model.BodyMultipart:
		return slices.Equal(a.Multipart, b.Multipart)
	case model.BodyFile:
		return a.File == b.File && a.ContentType == b.ContentType
	default:
		return true
	}
}

func authEqual(a, b model.Auth) bool {
	if a.Type != b.Type {
		return false
	}
	switch a.Type {
	case model.AuthBasic, model.AuthDigest:
		return a.Username == b.Username && a.Password == b.Password
	case model.AuthBearer:
		return a.Token == b.Token
	case model.AuthOAuth2:
		return a.OAuth2 == b.OAuth2
	default:
		return true
	}
}

func payloadsEqual(a, b model.Payload) bool {
	if a == nil && b == nil {
		return true
	}
	switch pa := a.(type) {
	case model.GraphQL:
		pb, ok := b.(model.GraphQL)
		return ok && pa == pb
	case model.WebSocket:
		pb, ok := b.(model.WebSocket)
		return ok && pa == pb
	case model.GRPC:
		pb, ok := b.(model.GRPC)
		return ok && pa.Method == pb.Method && pa.Message == pb.Message && pa.Authority == pb.Authority &&
			slices.Equal(pa.Protos.Files, pb.Protos.Files) && slices.Equal(pa.Protos.ImportPaths, pb.Protos.ImportPaths)
	default:
		return false
	}
}

func variableScopesEqual(a, b *model.VariableScope) bool {
	var av, bv map[string]string
	if a != nil {
		av = a.Variables
	}
	if b != nil {
		bv = b.Variables
	}
	return maps.Equal(av, bv)
}

// urlEdited keeps the query and path parameter tables in step with the URL.
func (s *Session) urlEdited() {
	if s.syncing {
		return
	}
	before := s.urlHistory.current
	s.syncing = true
	s.syncQueryFromURL()
	s.syncPathParams()
	s.syncing = false
	if !s.urlHistory.editing {
		s.urlHistory.record(before, s.urlSnapshot(), urlSingleEdit)
		s.url.ClearHistory()
	}
	s.touch()
}

// queryEdited rewrites the URL's query string from the query table.
func (s *Session) queryEdited() {
	if s.syncing {
		return
	}
	before := s.urlHistory.current
	before.text, before.cursor, before.anchor = s.url.GetText(), s.url.CursorIndex.Peek(), s.url.SelectionAnchor.Peek()
	s.syncing = true
	s.writeQueryToURL()
	s.syncing = false
	s.urlHistory.record(before, s.urlSnapshot(), urlSingleEdit)
	s.url.ClearHistory()
	s.touch()
}

// writeQueryToURL replaces the URL's query string with the enabled query
// rows, as an edit the user can undo.
func (s *Session) writeQueryToURL() {
	replaceToEnd(s.url, s.urlWithQuery(s.url.GetText()))
}

// urlWithQuery is raw with its query string replaced by the enabled query rows.
func (s *Session) urlWithQuery(raw string) string {
	base, fragment := raw, ""
	if i := strings.IndexByte(base, '#'); i >= 0 {
		base, fragment = base[:i], base[i:]
	}
	if i := strings.IndexByte(base, '?'); i >= 0 {
		base = base[:i]
	}
	var parts []string
	for _, kv := range s.query.Values() {
		if kv.Enabled {
			parts = append(parts, encodeQueryPart(kv.Name)+"="+encodeQueryPart(kv.Value))
		}
	}
	if len(parts) > 0 {
		base += "?" + strings.Join(parts, "&")
	}
	return base + fragment
}

// replaceToEnd replaces input's text as one undoable edit and puts the cursor
// at the end. ReplaceText clamps the cursor, and a byte count is never less
// than the grapheme count.
func replaceToEnd(input *t.TextInputState, text string) {
	input.ReplaceText(text, len(text))
}

// encodeQueryPart escapes a query component but leaves ${VAR} references readable.
func encodeQueryPart(s string) string {
	escaped := url.QueryEscape(s)
	for _, pair := range [][2]string{{"%24", "$"}, {"%7B", "{"}, {"%7D", "}"}} {
		escaped = strings.ReplaceAll(escaped, pair[0], pair[1])
	}
	return escaped
}

func (s *Session) syncQueryFromURL() {
	// A question mark inside the fragment is not a query delimiter.
	raw, _, _ := strings.Cut(s.url.GetText(), "#")
	q := strings.IndexByte(raw, '?')
	var parsed []model.KeyValue
	if q >= 0 {
		query := raw[q+1:]
		for _, part := range strings.Split(query, "&") {
			if part == "" {
				continue
			}
			name, value, _ := strings.Cut(part, "=")
			if decoded, err := url.QueryUnescape(name); err == nil {
				name = decoded
			}
			if decoded, err := url.QueryUnescape(value); err == nil {
				value = decoded
			}
			parsed = append(parsed, model.KeyValue{Name: name, Value: value, Enabled: true})
		}
	}
	// Disabled rows aren't in the URL, so keep them.
	for _, kv := range s.query.Values() {
		if !kv.Enabled {
			parsed = append(parsed, kv)
		}
	}
	if !sameKVs(parsed, s.query.Values()) {
		s.query.Load(parsed)
	}
}

// syncPathParams makes the path parameter rows match the :params in the URL,
// keeping values for names that still exist.
func (s *Session) syncPathParams() {
	names := model.PathParamNames(s.url.GetText())
	existing := map[string]string{}
	for _, kv := range s.pathParams.Values() {
		existing[kv.Name] = kv.Value
	}
	next := make([]model.KeyValue, 0, len(names))
	for _, name := range names {
		next = append(next, model.KeyValue{Name: name, Value: existing[name], Enabled: true})
	}
	if !sameKVs(next, s.pathParams.Values()) {
		s.pathParams.Load(next)
	}
}

func sameKVs(a, b []model.KeyValue) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Send starts an exchange using sender. Any in-flight exchange is cancelled.
// A gRPC call opens stream when it isn't nil. The response shows as it
// arrives, and onDone runs on the UI goroutine once it has all arrived.
func (s *Session) Send(sender client.Sender, call client.Call, onDone func(model.Request, *model.Response, model.Status)) {
	s.Cancel()
	req, stream := call.Request, call.Stream
	ctx, cancel := context.WithCancel(context.Background())
	s.generation++
	generation := s.generation
	s.cancel = cancel
	s.live = false
	s.stream = stream
	s.socket = call.Socket
	s.phase.Set(exchangeSending)
	s.err.Set(nil)
	s.trace.Set(nil)
	s.wire.Set(nil)
	s.traceState.reset()
	s.uploadProgress.Set(uploadProgress{})
	s.oauth.status.Set("")
	s.spinner.Start()
	inFlight := func() bool { return generation == s.generation && s.phase.Peek() == exchangeSending }

	call.OnAuth = func(status string) {
		s.dispatch(func() {
			if inFlight() {
				s.oauth.status.Set(status)
				if strings.HasPrefix(status, "Waiting for OAuth") {
					s.oauth.shimmer.Start()
				} else {
					s.oauth.shimmer.Stop()
				}
			}
		})
	}
	call.OnUpload = func(sent, total int64) {
		s.dispatch(func() {
			if inFlight() {
				s.uploadProgress.Set(uploadProgress{sent: sent, total: total, active: true})
			}
		})
	}
	call.OnTrace = func(event model.TraceEvent) {
		s.dispatch(func() {
			if generation == s.generation {
				s.trace.Set(mergeTrace(s.trace.Peek(), event))
			}
		})
	}
	call.OnUpdate = func(resp *model.Response) {
		s.dispatch(func() {
			if inFlight() {
				s.showLive(req, resp)
			}
		})
	}
	var sending interface {
		Ready() <-chan struct{}
		TakesMessages() bool
	}
	if stream != nil {
		sending = stream
	} else if call.Socket != nil {
		sending = call.Socket
	}
	if sending != nil {
		s.streaming.Set(streamStarting)
		go func() {
			select {
			case <-sending.Ready():
			case <-ctx.Done():
				return
			}
			s.dispatch(func() {
				if inFlight() && s.streaming.Peek() == streamStarting {
					s.streaming.Set(streamEnded)
					if sending.TakesMessages() {
						s.streaming.Set(streamOpen)
						s.streamShimmer.Start()
					}
				}
			})
		}()
	}
	go func() {
		resp, err := sender.Send(ctx, call)
		s.dispatch(func() {
			if generation != s.generation {
				return
			}
			cancelled := ctx.Err() != nil
			s.cancel = nil
			cancel()
			s.endStream()
			s.spinner.Stop()
			s.oauth.shimmer.Stop()
			switch {
			// A call the server answered is a response even once stopped.
			case err != nil && cancelled:
				s.phase.Set(exchangeCancelled)
			case err != nil:
				wire := client.WireOfError(err)
				s.err.Set(err)
				s.wire.Set(wire)
				s.traceState.update(wire, true)
				s.phase.Set(exchangeFailed)
			default:
				s.sent = req
				s.showResponse(resp, nil)
				s.phase.Set(exchangeDone)
				if onDone != nil {
					onDone(req, resp, s.responseStatus)
				}
			}
			s.settle()
		})
	}()
}

// whenSettled runs fn on the UI goroutine once the exchange in flight ends:
// answered, failed or cancelled.
func (s *Session) whenSettled(fn func()) { s.settled = append(s.settled, fn) }

func (s *Session) settle() {
	settled := s.settled
	s.settled = nil
	for _, fn := range settled {
		fn()
	}
}

// Cancel abandons the in-flight exchange, if any.
func (s *Session) Cancel() {
	if s.cancel == nil {
		return
	}
	s.cancel()
	s.cancel = nil
	s.generation++
	s.endStream()
	s.spinner.Stop()
	s.oauth.shimmer.Stop()
	s.phase.Set(exchangeCancelled)
	s.settle()
}

// Stop cancels the in-flight exchange but, unlike Cancel, still shows what
// it returns, so stopping a stream keeps the messages that arrived.
func (s *Session) Stop() {
	if s.socket != nil && s.socket.TakesMessages() {
		s.socket.Close()
		s.streaming.Set(streamEnded)
		return
	}
	if s.cancel != nil {
		s.cancel()
	}
}

func (s *Session) endStream() {
	s.streamShimmer.Stop()
	s.stream = nil
	s.socket = nil
	s.streaming.Set(streamNone)
}

// showLive shows the response so far of the exchange in flight, sent as
// req. After the first, an update keeps the body's cursor and scroll, so
// reading earlier messages isn't interrupted.
func (s *Session) showLive(req model.Request, resp *model.Response) {
	if !s.live {
		s.uploadProgress.Set(uploadProgress{})
		if resp.ContentType() == "text/event-stream" {
			s.streamShimmer.Start()
		}
		s.sent = req
		s.showResponse(resp, nil)
		s.live = true
		return
	}
	s.response.Set(resp)
	if resp.Wire != nil {
		s.wire.Set(resp.Wire)
		s.traceState.update(resp.Wire, false)
	}
	if len(resp.Events) > 0 {
		s.messages.update(s, resp.Events, false)
	} else {
		s.responseBody.SetText(formatBody(resp, s.prettifyJSON))
		s.setResponseJSON(resp.Body)
	}
	s.responseHeaders.SetRows(resp.Headers)
}

// showResponse displays resp. entry is non-nil when it came from history.
func (s *Session) showResponse(resp *model.Response, entry *model.HistoryEntry) {
	if entry != nil {
		s.sent, s.responseStatus = entry.Request, entry.Status
	} else {
		s.responseStatus = model.StatusOf(s.sent, resp)
	}
	s.response.Set(resp)
	s.fromHistory.Set(entry)
	s.prepareImagePreview(resp)
	if resp == nil {
		s.wire.Set(nil)
		s.traceState.reset()
		s.setResponseJSON(nil)
		return
	}
	s.trace.Set(resp.Trace)
	s.wire.Set(resp.Wire)
	s.traceState.update(resp.Wire, true)
	if len(resp.Events) > 0 {
		keep := s.live && s.phase.Peek() == exchangeSending && entry == nil
		s.messages.update(s, resp.Events, !keep)
	} else {
		if s.responseImage.Peek() == nil {
			s.responseBody.SetText(formatBody(resp, s.prettifyJSON))
		} else {
			// Don't split binary data into text-area graphemes unless the
			// user explicitly chooses to view the image as text.
			s.responseBody.SetText("")
		}
		s.setResponseJSON(resp.Body)
		s.responseBody.CursorIndex.Set(0)
		s.responseBodyScroll.SetOffset(0)
		s.responseBody.SelectionAnchor.Set(-1)
		s.responseVisual.Set(false)
		s.responseBodyHighlights.reset()
		s.responseBodyLines.reset()
	}
	s.responseHeaders.SetRows(resp.Headers)
	s.responseHeaders.ClearSelection()
	s.responseHeaders.ClearAnchor()
	s.responseHeadersScroll.SetOffset(0)
	s.responseCookies.SetRows(resp.Cookies)
	s.responseCookiesScroll.SetOffset(0)
	s.responseTrailers.SetRows(resp.Trailers)
	s.responseTrailers.ClearSelection()
	s.responseTrailers.ClearAnchor()
	s.responseTrailersScroll.SetOffset(0)
	if !slices.Contains(responseTabKeys(s.sent), s.responseTab.Peek()) {
		s.responseTab.Set("body")
	}
}

// mergeTrace replaces the event for the same stage or appends it.
func mergeTrace(events []model.TraceEvent, event model.TraceEvent) []model.TraceEvent {
	out := append([]model.TraceEvent(nil), events...)
	for i := range out {
		if out[i].Stage == event.Stage {
			out[i] = event
			return out
		}
	}
	return append(out, event)
}

// historyEntry builds a history record for a completed exchange whose
// response reads as status.
func historyEntry(id int64, req model.Request, resp *model.Response, status model.Status) model.HistoryEntry {
	return model.HistoryEntry{ID: id, Request: req.Clone(), Response: resp, SentAt: time.Now(), Status: status}
}
