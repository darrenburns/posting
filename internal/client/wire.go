package client

import (
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"mime"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"net/http/httptrace"

	"github.com/darrenburns/posting/v3/internal/model"
	"google.golang.org/grpc/metadata"
)

type rawWireHeader struct {
	name  string
	value string
}

// formatTLSState formats the negotiated TLS version and ALPN protocol.
func formatTLSState(state tls.ConnectionState) string {
	var version string
	switch state.Version {
	case tls.VersionTLS13:
		version = "TLS 1.3"
	case tls.VersionTLS12:
		version = "TLS 1.2"
	case tls.VersionTLS11:
		version = "TLS 1.1"
	case tls.VersionTLS10:
		version = "TLS 1.0"
	default:
		if state.Version == 0 {
			return ""
		}
		version = fmt.Sprintf("TLS 0x%x", state.Version)
	}
	if state.NegotiatedProtocol != "" {
		return version + " · " + state.NegotiatedProtocol
	}
	return version
}

func cookieNames(in []*http.Cookie) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, c := range in {
		if c.Name != "" {
			out = append(out, c.Name)
		}
	}
	return out
}

// userHeaderSet records enabled user-defined header names keyed by lowercase
// name, preserving the user's original capitalisation for display.
func userHeaderSet(headers []model.KeyValue) map[string]string {
	set := make(map[string]string, len(headers))
	for _, h := range headers {
		if h.Enabled && h.Name != "" {
			lower := strings.ToLower(strings.TrimSpace(h.Name))
			if _, exists := set[lower]; !exists {
				set[lower] = h.Name
			}
		}
	}
	return set
}

// buildWireBody summarizes the resolved request body without reading file bytes.
func buildWireBody(body model.Body, prepared *preparedBody) *model.WireBody {
	if prepared == nil {
		return nil
	}
	switch body.Type {
	case "", model.BodyNone:
		return nil
	case model.BodyRaw:
		if prepared.length == 0 {
			return nil
		}
		text, truncated := model.TruncateWireText(body.Raw, model.MaxWireBodyPreview)
		return &model.WireBody{
			Type:        model.BodyRaw,
			ContentType: prepared.contentType,
			Bytes:       prepared.length,
			Text:        text,
			Truncated:   truncated,
		}
	case model.BodyForm:
		if prepared.length == 0 {
			return nil
		}
		var encoded string
		if len(prepared.segments) > 0 {
			encoded = prepared.segments[0].text
		}
		text, truncated := model.TruncateWireText(encoded, model.MaxWireBodyPreview)
		return &model.WireBody{
			Type:        model.BodyForm,
			ContentType: prepared.contentType,
			Bytes:       prepared.length,
			Text:        text,
			Truncated:   truncated,
		}
	case model.BodyFile:
		return &model.WireBody{
			Type:        model.BodyFile,
			ContentType: prepared.contentType,
			Bytes:       prepared.length,
			File:        body.File,
		}
	case model.BodyMultipart:
		_, params, _ := mime.ParseMediaType(prepared.contentType)
		var fileSizes []int64
		for _, seg := range prepared.segments {
			if seg.info != nil {
				fileSizes = append(fileSizes, seg.info.Size())
			}
		}
		fileIdx := 0
		var parts []model.WirePart
		for _, p := range body.Multipart {
			if !p.Enabled {
				continue
			}
			wp := model.WirePart{
				Name:        p.Name,
				Filename:    p.Filename,
				ContentType: p.ContentType,
			}
			if p.Type == model.PartFile {
				wp.File = p.File
				if wp.Filename == "" {
					wp.Filename = filepath.Base(p.File)
				}
				if wp.ContentType == "" {
					wp.ContentType = model.FileContentType(p.File)
				}
				if fileIdx < len(fileSizes) {
					wp.Size = fileSizes[fileIdx]
					fileIdx++
				}
			} else {
				wp.Size = int64(len(p.Value))
				wp.Value, wp.Truncated = model.TruncateWireText(p.Value, 4<<10)
			}
			parts = append(parts, wp)
		}
		return &model.WireBody{
			Type:        model.BodyMultipart,
			ContentType: prepared.contentType,
			Boundary:    params["boundary"],
			Bytes:       prepared.length,
			Parts:       parts,
		}
	}
	return nil
}

func classifyWireHeaders(wrote []rawWireHeader, req *http.Request, userHeaders map[string]string, authActive, multipart bool, explicitCookies []string, hasJarCookies bool) []model.WireHeader {
	classify := func(name, value string) model.WireHeader {
		lower := strings.ToLower(name)
		display := http.CanonicalHeaderKey(name)
		if orig, ok := userHeaders[lower]; ok {
			display = orig
		}
		source := model.HeaderSourceAuto
		switch lower {
		case "authorization":
			if authActive {
				source = model.HeaderSourceAuth
			} else if _, ok := userHeaders[lower]; ok {
				source = model.HeaderSourceUser
			}
		case "cookie":
			if hasJarCookies {
				source = model.HeaderSourceCookie
			} else if len(explicitCookies) > 0 {
				source = model.HeaderSourceUser
			}
		case "content-type":
			if multipart {
				source = model.HeaderSourceAuto
			} else if _, ok := userHeaders[lower]; ok {
				source = model.HeaderSourceUser
			}
		default:
			if _, ok := userHeaders[lower]; ok {
				source = model.HeaderSourceUser
			}
		}
		return model.WireHeader{Name: display, Value: value, Source: source}
	}

	if len(wrote) > 0 {
		out := make([]model.WireHeader, 0, len(wrote))
		for _, h := range wrote {
			if strings.HasPrefix(h.name, ":") {
				continue
			}
			out = append(out, classify(h.name, h.value))
		}
		return out
	}

	if req == nil {
		return nil
	}
	var out []model.WireHeader
	host := req.Host
	if host == "" && req.URL != nil {
		host = req.URL.Host
	}
	if host != "" {
		out = append(out, classify("Host", host))
	}
	names := make([]string, 0, len(req.Header))
	for name := range req.Header {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, value := range req.Header[name] {
			out = append(out, classify(name, value))
		}
	}
	return out
}

// wireRoundTripper wraps an http.RoundTripper to record per-hop wire metadata,
// headers, cookies, connection/TLS details, and stage timings.
type wireRoundTripper struct {
	base        http.RoundTripper
	onTrace     func(model.TraceEvent)
	userHeaders map[string]string
	multipart   bool
	wireBody    *model.WireBody
	jar         http.CookieJar

	mu              sync.Mutex
	hops            []model.WireHop
	nextKind        model.WireHopKind
	nextNotes       []string
	authActive      bool
	explicitCookies []string
	lastTrace       *tracer
	lastStarted     time.Time
}

func newWireRoundTripper(base http.RoundTripper, onTrace func(model.TraceEvent), userHeaders map[string]string, authActive, multipart bool, wireBody *model.WireBody, jar http.CookieJar) *wireRoundTripper {
	return &wireRoundTripper{
		base:        base,
		onTrace:     onTrace,
		userHeaders: userHeaders,
		authActive:  authActive,
		multipart:   multipart,
		wireBody:    wireBody,
		jar:         jar,
		nextKind:    model.WireHopInitial,
	}
}

func (w *wireRoundTripper) setExplicitCookies(cookies []string) {
	w.mu.Lock()
	w.explicitCookies = append([]string(nil), cookies...)
	w.mu.Unlock()
}

func (w *wireRoundTripper) prepareNext(kind model.WireHopKind, notes []string, explicitCookies []string, authActive bool) {
	w.mu.Lock()
	w.nextKind = kind
	w.nextNotes = append([]string(nil), notes...)
	w.explicitCookies = append([]string(nil), explicitCookies...)
	w.authActive = authActive
	w.mu.Unlock()
}

func (w *wireRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	w.mu.Lock()
	index := len(w.hops) + 1
	kind := w.nextKind
	if kind == "" {
		kind = model.WireHopInitial
	}
	notes := w.nextNotes
	w.nextNotes = nil
	authActive := w.authActive
	explicitCookies := append([]string(nil), w.explicitCookies...)
	w.mu.Unlock()

	hasJarCookies := w.jar != nil && r.URL != nil && len(w.jar.Cookies(r.URL)) > 0

	hopTracer := newTracer(w.onTrace, r.URL != nil && r.URL.Scheme == "https")
	hopReq := r.WithContext(httptrace.WithClientTrace(r.Context(), hopTracer.clientTrace()))
	started := time.Now()
	hopTracer.start(model.TraceConnect)

	resp, err := w.base.RoundTrip(hopReq)

	meta := hopTracer.snapshotMeta()
	authority := meta.authority
	if authority == "" {
		authority = r.Host
	}
	if authority == "" && r.URL != nil {
		authority = r.URL.Host
	}
	hop := model.WireHop{
		Index:      index,
		Kind:       kind,
		Method:     model.Method(r.Method),
		URL:        r.URL.String(),
		Authority:  authority,
		RemoteAddr: meta.remoteAddr,
		TLS:        meta.tls,
		ReusedConn: meta.reused,
		Headers:    classifyWireHeaders(meta.headers, r, w.userHeaders, authActive, w.multipart, explicitCookies, hasJarCookies),
		Notes:      notes,
		Duration:   time.Since(started),
	}
	if r.Body != nil && r.Body != http.NoBody && w.wireBody != nil {
		bodyCopy := *w.wireBody
		hop.Body = &bodyCopy
	}
	if err != nil {
		hopTracer.fail()
		hop.Error = err.Error()
		hop.Trace = hopTracer.events()
		w.mu.Lock()
		w.hops = append(w.hops, hop)
		w.lastTrace = hopTracer
		w.lastStarted = started
		w.mu.Unlock()
		return nil, err
	}

	hopTracer.complete(model.TraceReceiveHeaders)
	hop.Proto = resp.Proto
	hop.StatusCode = resp.StatusCode
	hop.Reason = reason(resp)
	hop.Location = resp.Header.Get("Location")
	hop.SetCookies = cookieNames(resp.Cookies())
	hop.Trace = hopTracer.events()

	w.mu.Lock()
	w.hops = append(w.hops, hop)
	w.lastTrace = hopTracer
	w.lastStarted = started
	w.mu.Unlock()
	return resp, nil
}

func (w *wireRoundTripper) lastTracer() *tracer {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lastTrace
}

// syncFinal updates the last recorded hop's trace and duration after the
// response body has been read or closed.
func (w *wireRoundTripper) syncFinal() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.hops) == 0 || w.lastTrace == nil {
		return
	}
	last := &w.hops[len(w.hops)-1]
	last.Trace = w.lastTrace.events()
	if !w.lastStarted.IsZero() {
		last.Duration = time.Since(w.lastStarted)
	}
}

func (w *wireRoundTripper) exchange() *model.WireExchange {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.hops) == 0 {
		return nil
	}
	hops := make([]model.WireHop, len(w.hops))
	for i, h := range w.hops {
		h.Headers = append([]model.WireHeader(nil), h.Headers...)
		h.Notes = append([]string(nil), h.Notes...)
		h.SetCookies = append([]string(nil), h.SetCookies...)
		h.Trace = append([]model.TraceEvent(nil), h.Trace...)
		hops[i] = h
	}
	return &model.WireExchange{Hops: hops}
}

// buildGRPCWireHeaders constructs the outgoing gRPC metadata and framing headers
// with source provenance.
func buildGRPCWireHeaders(md metadata.MD, userHeaders map[string]string, authActive bool, userAgent string, timeout time.Duration, streaming bool) []model.WireHeader {
	var out []model.WireHeader
	out = append(out,
		model.WireHeader{Name: "content-type", Value: "application/grpc", Source: model.HeaderSourceAuto},
		model.WireHeader{Name: "te", Value: "trailers", Source: model.HeaderSourceAuto},
	)
	if !streaming && timeout > 0 {
		out = append(out, model.WireHeader{Name: "grpc-timeout", Value: formatGRPCTimeout(timeout), Source: model.HeaderSourceAuto})
	}
	keys := make([]string, 0, len(md))
	hasUA := false
	for k := range md {
		if k == "user-agent" {
			hasUA = true
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if !hasUA && userAgent != "" {
		source := model.HeaderSourceAuto
		if _, ok := userHeaders["user-agent"]; ok {
			source = model.HeaderSourceUser
		}
		out = append(out, model.WireHeader{Name: "user-agent", Value: userAgent, Source: source})
	}
	for _, k := range keys {
		source := model.HeaderSourceUser
		switch k {
		case "authorization":
			if authActive {
				source = model.HeaderSourceAuth
			}
		case "user-agent":
			if _, ok := userHeaders["user-agent"]; !ok {
				source = model.HeaderSourceAuto
			}
		default:
			if _, ok := userHeaders[k]; !ok {
				source = model.HeaderSourceAuto
			}
		}
		for _, v := range md[k] {
			if strings.HasSuffix(k, "-bin") {
				v = base64.StdEncoding.EncodeToString([]byte(v))
			}
			out = append(out, model.WireHeader{Name: k, Value: v, Source: source})
		}
	}
	return out
}

func formatGRPCTimeout(d time.Duration) string {
	if d >= time.Second && d%time.Second == 0 {
		return fmt.Sprintf("%dS", d/time.Second)
	}
	return fmt.Sprintf("%dm", max(int64(1), d.Milliseconds()))
}
