package client

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptrace"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/darrenburns/posting/v3/internal/model"
)

// maxBodyBytes caps how much of a response body is read into memory.
const maxBodyBytes = 64 << 20

// HTTP sends requests over the network with net/http.
//
// Cookies set by responses are kept for the life of the client and attached
// to later requests that have the Attach cookies option on.
type HTTP struct {
	// UserAgent is sent when the request doesn't set one.
	UserAgent string
	TLS       TLSSettings
	OAuth     *OAuth
	// Root is the collection directory that upload paths are relative to.
	Root string

	once   sync.Once
	jar    http.CookieJar
	tls    tlsMaterial
	tlsErr error
}

// NewHTTP returns a client that identifies itself as userAgent.
func NewHTTP(userAgent string, settings TLSSettings) *HTTP {
	return &HTTP{UserAgent: userAgent, TLS: settings}
}

func (h *HTTP) init() {
	h.once.Do(func() {
		h.jar, _ = cookiejar.New(nil)
		h.tls, h.tlsErr = loadTLS(h.TLS)
	})
}

// Send performs the request described by call.
func (h *HTTP) Send(ctx context.Context, call Call) (*model.Response, error) {
	h.init()
	if h.tlsErr != nil {
		return nil, h.tlsErr
	}
	req, err := model.Resolve(call.Request, call.Lookup)
	if err != nil {
		return nil, err
	}
	req, ok := model.Lower(req)
	if !ok {
		return nil, fmt.Errorf("%s requests aren't sent over HTTP", call.Request.Kind().Label)
	}
	target, err := url.Parse(req.URL)
	if err != nil {
		return nil, fmt.Errorf("invalid URL %q: %w", req.URL, err)
	}
	if target.Host == "" {
		return nil, fmt.Errorf("invalid URL %q: no host", req.URL)
	}
	if target.Scheme != "http" && target.Scheme != "https" {
		return nil, fmt.Errorf("unsupported scheme %q", target.Scheme)
	}
	// Browser authorization has its own budget; the API request's timeout
	// starts only after login, and runtime credentials never leave this copy.
	req.Auth, err = h.OAuth.authorize(ctx, req, true, call.OnAuth)
	if err != nil {
		return nil, err
	}

	timeout := req.Options.TimeoutSeconds
	if timeout <= 0 {
		timeout = model.DefaultOptions().TimeoutSeconds
	}
	// Keep the request cancellable while allowing an interactive SSE response
	// to outlive its initial timeout once its headers have arrived. A caller's
	// own deadline is still inherited and headless requests keep this budget.
	ctx, cancel := context.WithCancelCause(ctx)
	timer := time.AfterFunc(time.Duration(timeout*float64(time.Second)), func() { cancel(context.DeadlineExceeded) })
	defer cancel(nil)
	defer timer.Stop()

	transport, err := h.transport(req)
	if err != nil {
		return nil, err
	}
	defer transport.CloseIdleConnections()
	httpClient := &http.Client{Transport: transport}
	if req.Options.AttachCookies {
		httpClient.Jar = h.jar
	}

	body, err := prepareBody(req.Body, h.Root)
	if err != nil {
		return nil, err
	}
	if req.Body.Type == model.BodyMultipart {
		for _, header := range req.Headers {
			if !header.Enabled || !strings.EqualFold(header.Name, "Content-Type") {
				continue
			}
			typ, params, err := mime.ParseMediaType(header.Value)
			if err != nil || typ != "multipart/form-data" || len(params) != 0 {
				return nil, fmt.Errorf("multipart Content-Type is generated with its boundary; remove the manual Content-Type header or set it to multipart/form-data without parameters")
			}
		}
	}
	var progress func(int64, int64)
	if req.Body.Type == model.BodyMultipart || req.Body.Type == model.BodyFile {
		progress = call.OnUpload
	}
	wireRT := newWireRoundTripper(
		transport,
		call.OnTrace,
		userHeaderSet(call.Request.Headers),
		req.Auth.Type != model.AuthNone,
		req.Body.Type == model.BodyMultipart,
		buildWireBody(req.Body, body),
		httpClient.Jar,
	)
	httpClient.Transport = wireRT
	started := time.Now()
	build := func() (*http.Request, error) {
		r, err := http.NewRequestWithContext(ctx, string(req.Method), req.URL, nil)
		if err != nil {
			return nil, err
		}
		r.GetBody = func() (io.ReadCloser, error) { return body.open(ctx, progress) }
		r.Body, err = r.GetBody()
		if err != nil {
			return nil, err
		}
		r.ContentLength = body.length
		if body.length == 0 {
			r.Body.Close()
			r.Body = http.NoBody
		}
		for _, hdr := range req.Headers {
			if hdr.Enabled && hdr.Name != "" {
				// net/http sends Request.Host rather than a Host header.
				if strings.EqualFold(hdr.Name, "Host") {
					r.Host = hdr.Value
					continue
				}
				r.Header.Add(hdr.Name, hdr.Value)
			}
		}
		_, contentTypePresent := r.Header["Content-Type"]
		if body.contentType != "" && (!contentTypePresent || req.Body.Type == model.BodyMultipart) {
			r.Header.Set("Content-Type", body.contentType)
		}
		if r.Header.Get("User-Agent") == "" && h.UserAgent != "" {
			r.Header.Set("User-Agent", h.UserAgent)
		}
		switch req.Auth.Type {
		case model.AuthBasic:
			r.SetBasicAuth(req.Auth.Username, req.Auth.Password)
		case model.AuthBearer:
			r.Header.Set("Authorization", "Bearer "+req.Auth.Token)
		}
		return r, nil
	}

	httpReq, err := build()
	if err != nil {
		return nil, err
	}
	defer httpReq.Body.Close()
	// Remember explicit cookies before Client.Do adds the jar's cookies. A
	// Digest retry must let the jar attach its current cookies only once,
	// including any cookies set by the challenge or a redirect.
	explicitCookies := append([]string(nil), httpReq.Header.Values("Cookie")...)
	wireRT.setExplicitCookies(explicitCookies)
	credentialsAllowed := true
	var digest *digestChallenge
	httpClient.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if !req.Options.FollowRedirects {
			return http.ErrUseLastResponse
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		prev := via[len(via)-1]
		hadAuth := prev.Header.Get("Authorization") != ""
		var notes []string
		if r.Method != prev.Method {
			notes = append(notes, fmt.Sprintf("Method changed %s → %s", prev.Method, r.Method))
		}
		authNoteAdded := false
		if call.Request.Auth.Type == model.AuthOAuth2 && (r.URL.Scheme != target.Scheme || !strings.EqualFold(r.URL.Host, target.Host)) {
			// net/http normally forwards credentials to subdomains too.
			// An OAuth token is only for the original resource origin.
			r.Header.Del("Authorization")
			if hadAuth {
				notes = append(notes, "Authorization stripped: cross-origin OAuth redirect")
				authNoteAdded = true
			}
		}
		explicitCookies = append([]string(nil), r.Header.Values("Cookie")...)
		// A challenge at another host must not acquire the original host's
		// credentials, nor should a downgrade from HTTPS expose them.
		if !strings.EqualFold(r.URL.Hostname(), target.Hostname()) || (target.Scheme == "https" && r.URL.Scheme != "https") {
			credentialsAllowed = false
		}
		if !credentialsAllowed {
			r.Header.Del("Authorization")
			if hadAuth && !authNoteAdded {
				if target.Scheme == "https" && r.URL.Scheme != "https" {
					notes = append(notes, "Authorization stripped: HTTPS → HTTP downgrade")
				} else {
					notes = append(notes, "Authorization stripped: cross-host redirect")
				}
			}
		} else if digest != nil {
			authorization, err := digest.authorize(r.Method, r.URL, req.Auth.Username, req.Auth.Password, nil)
			if err != nil {
				return err
			}
			r.Header.Set("Authorization", authorization)
		}
		wireRT.prepareNext(model.WireHopRedirect, notes, explicitCookies, req.Auth.Type != model.AuthNone && r.Header.Get("Authorization") != "")
		return nil
	}
	resp, err := httpClient.Do(httpReq)
	if err == nil && credentialsAllowed && req.Auth.Type == model.AuthDigest && resp.StatusCode == http.StatusUnauthorized {
		if challenge, ok := parseDigestChallenge(resp.Header.Values("WWW-Authenticate")); ok {
			digest = &challenge
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyBytes))
			resp.Body.Close()
			authorization, authErr := challenge.authorize(resp.Request.Method, resp.Request.URL, req.Auth.Username, req.Auth.Password, nil)
			if authErr != nil {
				return nil, authErr
			}
			// Retry the request that was challenged. Rebuilding the original
			// request would repeat redirecting POSTs and sign the wrong method
			// after a 301/302/303 changes it to GET.
			httpReq = resp.Request.Clone(resp.Request.Context())
			if httpReq.Body != nil && httpReq.Body != http.NoBody {
				httpReq.Body, err = httpReq.GetBody()
			}
			httpReq.Header.Set("Authorization", authorization)
			if httpClient.Jar != nil {
				httpReq.Header.Del("Cookie")
				for _, cookie := range explicitCookies {
					httpReq.Header.Add("Cookie", cookie)
				}
			}
			if err == nil {
				wireRT.prepareNext(model.WireHopDigestRetry, []string{"Retrying after 401 Digest challenge"}, explicitCookies, true)
				resp, err = httpClient.Do(httpReq)
			}
		}
	}
	if err != nil {
		desc := describeError(ctx, err, timeout)
		if wire := wireRT.exchange(); wire != nil {
			return nil, &ExchangeError{Err: desc, Wire: wire}
		}
		return nil, desc
	}
	defer resp.Body.Close()
	hopTracer := wireRT.lastTracer()

	hopTracer.start(model.TraceReceiveBody)
	contentType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if contentType == "text/event-stream" && req.Method != model.MethodHead {
		if call.OnUpdate != nil {
			timer.Stop()
		}
		return receiveSSE(ctx, call, resp, wireRT, started, timeout), nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		hopTracer.fail()
		wireRT.syncFinal()
		desc := describeError(ctx, err, timeout)
		if wire := wireRT.exchange(); wire != nil {
			return nil, &ExchangeError{Err: desc, Wire: wire}
		}
		return nil, desc
	}
	truncated := len(raw) > maxBodyBytes
	if truncated {
		raw = raw[:maxBodyBytes]
	} else {
		var decodedTruncated bool
		raw, decodedTruncated = decompress(raw, resp.Header.Get("Content-Encoding"))
		truncated = decodedTruncated
	}
	var streamError string
	if truncated {
		streamError = fmt.Sprintf("response exceeded %s", model.FormatBytes(maxBodyBytes))
	}
	hopTracer.complete(model.TraceReceiveBody)
	hopTracer.start(model.TraceClosed)
	resp.Body.Close()
	hopTracer.complete(model.TraceClosed)
	wireRT.syncFinal()

	return &model.Response{
		StatusCode:  resp.StatusCode,
		Reason:      reason(resp),
		Proto:       resp.Proto,
		Headers:     headers(resp.Header),
		Cookies:     cookies(resp.Cookies()),
		Body:        raw,
		StreamError: streamError,
		Elapsed:     time.Since(started),
		ReceivedAt:  time.Now(),
		Trace:       hopTracer.events(),
		Wire:        wireRT.exchange(),
		URL:         resp.Request.URL.String(),
		Method:      req.Method,
	}, nil
}

func (h *HTTP) transport(req model.Request) (*http.Transport, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = h.tls.config(req.Options.VerifySSL)
	// Bodies are decompressed below, whatever Accept-Encoding the user
	// sent, so the transport's own gzip handling isn't needed.
	transport.DisableCompression = true
	if proxy := strings.TrimSpace(req.Options.ProxyURL); proxy != "" {
		proxyURL, err := url.Parse(proxy)
		if err != nil || proxyURL.Host == "" {
			return nil, fmt.Errorf("invalid proxy URL %q", proxy)
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	return transport, nil
}

// encodeBody returns the bytes to send and the Content-Type they imply.
func encodeBody(body model.Body) ([]byte, string) {
	switch body.Type {
	case model.BodyRaw:
		return []byte(body.Raw), body.ContentType
	case model.BodyForm:
		values := url.Values{}
		var order []string
		for _, f := range body.Form {
			if f.Enabled && f.Name != "" {
				if _, seen := values[f.Name]; !seen {
					order = append(order, f.Name)
				}
				values.Add(f.Name, f.Value)
			}
		}
		// url.Values.Encode sorts by key; keep the order the user wrote.
		var parts []string
		for _, name := range order {
			for _, value := range values[name] {
				parts = append(parts, url.QueryEscape(name)+"="+url.QueryEscape(value))
			}
		}
		return []byte(strings.Join(parts, "&")), "application/x-www-form-urlencoded"
	}
	return nil, ""
}

// decompress undoes gzip or deflate encoding. Other encodings, and bodies
// that fail to decode, are returned as they arrived. The bool reports that
// the decoded body exceeded maxBodyBytes and was cut to that size.
func decompress(body []byte, encoding string) ([]byte, bool) {
	var reader io.ReadCloser
	var err error
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "gzip", "x-gzip":
		reader, err = gzip.NewReader(bytes.NewReader(body))
	case "deflate":
		// HTTP deflate uses a zlib wrapper; accept legacy raw streams too.
		reader, err = zlib.NewReader(bytes.NewReader(body))
		if err != nil {
			reader = flate.NewReader(bytes.NewReader(body))
			err = nil
		}
	default:
		return body, false
	}
	if err != nil {
		return body, false
	}
	defer reader.Close()
	decoded, err := io.ReadAll(io.LimitReader(reader, maxBodyBytes+1))
	if err != nil {
		return body, false
	}
	if len(decoded) > maxBodyBytes {
		return decoded[:maxBodyBytes], true
	}
	return decoded, false
}

func reason(resp *http.Response) string {
	if _, text, ok := strings.Cut(resp.Status, " "); ok && text != "" {
		return text
	}
	return http.StatusText(resp.StatusCode)
}

// headers flattens the response headers, sorted by name since net/http
// doesn't keep the order they arrived in.
func headers(h http.Header) []model.Header {
	names := make([]string, 0, len(h))
	for name := range h {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []model.Header
	for _, name := range names {
		for _, value := range h[name] {
			out = append(out, model.Header{Name: name, Value: value})
		}
	}
	return out
}

func cookies(in []*http.Cookie) []model.Cookie {
	out := make([]model.Cookie, 0, len(in))
	for _, c := range in {
		cookie := model.Cookie{Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path, HTTPOnly: c.HttpOnly, Secure: c.Secure}
		if !c.Expires.IsZero() {
			cookie.Expires = c.Expires.UTC().Format(time.RFC1123)
		}
		out = append(out, cookie)
	}
	return out
}

// describeError turns transport errors into messages worth showing.
func describeError(ctx context.Context, err error, timeout float64) error {
	if errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		return fmt.Errorf("request timed out after %gs", timeout)
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return fmt.Errorf("couldn't resolve host %q", dnsErr.Name)
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return fmt.Errorf("couldn't connect to %s: %v", opErr.Addr, opErr.Err)
	}
	var certErr *tls.CertificateVerificationError
	if errors.As(err, &certErr) {
		return fmt.Errorf("SSL certificate verification failed: %v (turn off Verify SSL in Options to skip it)", certErr.Err)
	}
	return err
}

// tracer turns httptrace callbacks into Posting's trace stages and captures
// connection, TLS, and wire-header metadata for the hop. Callbacks come from
// the transport's goroutines, so it locks.
type tracer struct {
	mu         sync.Mutex
	report     func(model.TraceEvent)
	https      bool
	started    map[model.TraceStage]time.Time
	finished   map[model.TraceStage]model.TraceEvent
	remoteAddr string
	tls        string
	reused     bool
	authority  string
	headers    []rawWireHeader
}

type traceMeta struct {
	remoteAddr string
	tls        string
	reused     bool
	authority  string
	headers    []rawWireHeader
}

func (t *tracer) snapshotMeta() traceMeta {
	t.mu.Lock()
	defer t.mu.Unlock()
	return traceMeta{
		remoteAddr: t.remoteAddr,
		tls:        t.tls,
		reused:     t.reused,
		authority:  t.authority,
		headers:    append([]rawWireHeader(nil), t.headers...),
	}
}

func newTracer(report func(model.TraceEvent), https bool) *tracer {
	return &tracer{
		report:   report,
		https:    https,
		started:  map[model.TraceStage]time.Time{},
		finished: map[model.TraceStage]model.TraceEvent{},
	}
}

func (t *tracer) emit(event model.TraceEvent) {
	if t.report != nil {
		t.report(event)
	}
}

func (t *tracer) start(stage model.TraceStage) {
	t.mu.Lock()
	t.started[stage] = time.Now()
	t.mu.Unlock()
	t.emit(model.TraceEvent{Stage: stage, State: model.TraceStarted})
}

func (t *tracer) complete(stage model.TraceStage) {
	t.mu.Lock()
	began, ok := t.started[stage]
	if !ok {
		began = time.Now()
	}
	event := model.TraceEvent{Stage: stage, State: model.TraceComplete, Duration: time.Since(began)}
	t.finished[stage] = event
	t.mu.Unlock()
	t.emit(event)
}

func (t *tracer) skip(stage model.TraceStage) {
	event := model.TraceEvent{Stage: stage, State: model.TraceSkipped}
	t.mu.Lock()
	t.finished[stage] = event
	t.mu.Unlock()
	t.emit(event)
}

// fail marks the stage in progress as failed.
func (t *tracer) fail() {
	t.mu.Lock()
	var failed []model.TraceStage
	for _, stage := range model.TraceStages {
		if _, began := t.started[stage]; began {
			if _, done := t.finished[stage]; !done {
				t.finished[stage] = model.TraceEvent{Stage: stage, State: model.TraceFailed, Duration: time.Since(t.started[stage])}
				failed = append(failed, stage)
			}
		}
	}
	t.mu.Unlock()
	for _, stage := range failed {
		t.emit(model.TraceEvent{Stage: stage, State: model.TraceFailed})
	}
}

func (t *tracer) events() []model.TraceEvent {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []model.TraceEvent
	for _, stage := range model.TraceStages {
		if event, ok := t.finished[stage]; ok {
			out = append(out, event)
		}
	}
	return out
}

func (t *tracer) clientTrace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			t.mu.Lock()
			if info.Conn != nil && info.Conn.RemoteAddr() != nil {
				t.remoteAddr = info.Conn.RemoteAddr().String()
			}
			t.reused = info.Reused
			// A pooled connection retry fires GotConn again before rewriting headers.
			t.headers = nil
			t.authority = ""
			t.mu.Unlock()
			if info.Reused {
				// No new connection: nothing to connect or handshake.
				t.complete(model.TraceConnect)
				if t.https {
					t.skip(model.TraceTLS)
				}
			}
			if !t.https {
				t.skip(model.TraceTLS)
			}
			t.start(model.TraceSendHeaders)
		},
		ConnectDone: func(_, _ string, err error) {
			if err == nil {
				t.complete(model.TraceConnect)
			}
		},
		TLSHandshakeStart: func() { t.start(model.TraceTLS) },
		TLSHandshakeDone: func(state tls.ConnectionState, err error) {
			if err == nil {
				t.mu.Lock()
				t.tls = formatTLSState(state)
				t.mu.Unlock()
				t.complete(model.TraceTLS)
			}
		},
		WroteHeaderField: func(key string, values []string) {
			t.mu.Lock()
			if key == ":authority" && len(values) > 0 {
				t.authority = values[0]
			}
			for _, value := range values {
				t.headers = append(t.headers, rawWireHeader{name: key, value: value})
			}
			t.mu.Unlock()
		},
		WroteHeaders: func() {
			t.complete(model.TraceSendHeaders)
			t.start(model.TraceSendBody)
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				t.complete(model.TraceSendBody)
				t.start(model.TraceReceiveHeaders)
			}
		},
	}
}
