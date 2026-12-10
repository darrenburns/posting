package model

import (
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxWireBodyPreview caps how many bytes of a resolved request body are kept
// in memory for Trace inspection.
const MaxWireBodyPreview = 64 << 10

// HeaderSource identifies where an outgoing wire header or metadata entry came from.
type HeaderSource string

const (
	HeaderSourceUser   HeaderSource = "user"
	HeaderSourceAuth   HeaderSource = "auth"
	HeaderSourceCookie HeaderSource = "cookie"
	HeaderSourceAuto   HeaderSource = "auto"
)

// WireHeader is one header or metadata entry sent over the wire.
type WireHeader struct {
	Name   string
	Value  string
	Source HeaderSource
}

// WirePart summarizes one multipart/form-data part sent on the wire without
// retaining uploaded file contents in memory.
type WirePart struct {
	Name        string
	Filename    string
	ContentType string
	File        string
	Size        int64
	Value       string
	Truncated   bool
}

// WireBody summarizes the request payload sent on a wire hop.
type WireBody struct {
	Type        BodyType
	ContentType string
	Boundary    string
	Bytes       int64
	Text        string
	Truncated   bool
	File        string
	Parts       []WirePart
}

// WireHopKind describes why a wire hop occurred.
type WireHopKind string

const (
	WireHopInitial     WireHopKind = "initial"
	WireHopRedirect    WireHopKind = "redirect"
	WireHopDigestRetry WireHopKind = "digest_retry"
	WireHopWSUpgrade   WireHopKind = "ws_upgrade"
	WireHopGRPCCall    WireHopKind = "grpc_call"
)

// WireHop records one network attempt: the resolved request that went over the
// wire, connection and TLS metadata, per-hop timing, and its outcome.
type WireHop struct {
	Index      int
	Kind       WireHopKind
	Method     Method
	RPCMethod  string // "/pkg.Service/Method" for gRPC calls
	URL        string
	Proto      string // "HTTP/1.1", "HTTP/2.0", "gRPC", "WebSocket"
	Authority  string // Host header or gRPC :authority
	RemoteAddr string
	TLS        string // e.g. "TLS 1.3 · h2"
	ReusedConn bool
	Headers    []WireHeader
	Body       *WireBody
	StatusCode int
	Reason     string
	Location   string
	SetCookies []string
	Notes      []string
	Error      string
	Duration   time.Duration
	Trace      []TraceEvent
}

// WireExchange is the chronological sequence of wire hops for one Send.
// It is kept in memory for the current session only and never persisted to disk.
type WireExchange struct {
	Hops []WireHop
}

// TruncateWireText caps s to at most maxBytes on a valid UTF-8 boundary.
func TruncateWireText(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

const maskedPlaceholder = "••••••••••"

// IsSensitiveHeaderName reports whether a header, metadata key, or query
// parameter name likely holds a secret.
func IsSensitiveHeaderName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "authorization" || lower == "proxy-authorization" || lower == "cookie" {
		return true
	}
	normalized := strings.ReplaceAll(lower, "-", "_")
	return IsSensitiveName(normalized)
}

// MaskWireHeader masks credential values in outgoing headers while keeping
// structural details (auth scheme, Digest non-secret params, cookie names)
// readable for debugging.
func MaskWireHeader(name, value string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "authorization", "proxy-authorization":
		return maskAuthorization(value), true
	case "cookie":
		return maskCookieHeader(value), true
	}
	if IsSensitiveHeaderName(lower) {
		if value == "" {
			return "", false
		}
		return maskedPlaceholder, true
	}
	return value, false
}

func maskAuthorization(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	scheme, rest, ok := strings.Cut(trimmed, " ")
	if !ok {
		return maskedPlaceholder
	}
	if strings.EqualFold(scheme, "Digest") {
		return scheme + " " + maskDigestParams(rest)
	}
	return scheme + " " + maskedPlaceholder
}

// maskDigestParams redacts secret/proof fields in a Digest Authorization header
// while keeping diagnostic fields (username, realm, uri, algorithm, qop, nc).
func maskDigestParams(params string) string {
	var out []string
	for len(params) > 0 {
		params = strings.TrimLeft(params, " ,")
		if params == "" {
			break
		}
		eq := strings.IndexByte(params, '=')
		if eq < 0 {
			out = append(out, maskedPlaceholder)
			break
		}
		key := strings.TrimSpace(params[:eq])
		rest := params[eq+1:]
		var rawVal string
		if strings.HasPrefix(rest, `"`) {
			end := 1
			for end < len(rest) && rest[end] != '"' {
				if rest[end] == '\\' && end+1 < len(rest) {
					end++
				}
				end++
			}
			if end < len(rest) {
				rawVal = rest[:end+1]
				params = rest[end+1:]
			} else {
				rawVal = rest
				params = ""
			}
		} else {
			end := strings.IndexByte(rest, ',')
			if end < 0 {
				rawVal = strings.TrimSpace(rest)
				params = ""
			} else {
				rawVal = strings.TrimSpace(rest[:end])
				params = rest[end+1:]
			}
		}
		switch strings.ToLower(key) {
		case "response", "opaque", "nonce", "cnonce":
			if strings.HasPrefix(rawVal, `"`) {
				rawVal = `"` + maskedPlaceholder + `"`
			} else {
				rawVal = maskedPlaceholder
			}
		}
		out = append(out, key+"="+rawVal)
	}
	return strings.Join(out, ", ")
}

func maskCookieHeader(value string) string {
	parts := strings.Split(value, ";")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if name, _, ok := strings.Cut(part, "="); ok {
			out = append(out, strings.TrimSpace(name)+"="+maskedPlaceholder)
		} else {
			out = append(out, maskedPlaceholder)
		}
	}
	return strings.Join(out, "; ")
}

// MaskWireURL masks embedded URL passwords and sensitive query parameter values.
func MaskWireURL(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return raw, false
	}
	masked := false
	if u.User != nil {
		if _, hasPass := u.User.Password(); hasPass {
			u.User = url.UserPassword(u.User.Username(), maskedPlaceholder)
			masked = true
		}
	}
	if u.RawQuery != "" {
		parts := strings.Split(u.RawQuery, "&")
		for i, part := range parts {
			if part == "" {
				continue
			}
			k, _, hasVal := strings.Cut(part, "=")
			if !hasVal {
				continue
			}
			decodedKey := k
			if dk, err := url.QueryUnescape(k); err == nil {
				decodedKey = dk
			}
			if IsSensitiveHeaderName(decodedKey) {
				parts[i] = k + "=" + maskedPlaceholder
				masked = true
			}
		}
		if masked {
			u.RawQuery = strings.Join(parts, "&")
		}
	}
	if !masked {
		return raw, false
	}
	// url.URL.String percent-encodes the bullet mask in Userinfo; keep it readable.
	return strings.ReplaceAll(u.String(), url.QueryEscape(maskedPlaceholder), maskedPlaceholder), true
}

// HasSensitiveData reports whether hop contains any values that are masked by default.
func (h WireHop) HasSensitiveData() bool {
	if _, sensitive := MaskWireURL(h.URL); sensitive {
		return true
	}
	for _, hdr := range h.Headers {
		if _, sensitive := MaskWireHeader(hdr.Name, hdr.Value); sensitive {
			return true
		}
	}
	return false
}
