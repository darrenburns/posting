package model

import (
	"net/url"
	"strings"
)

// splitURLPath isolates the path without decoding it. A query or fragment can
// itself contain a URL, so set it aside before looking for a scheme or slash.
func splitURLPath(rawURL string) (prefix, path, suffix string) {
	base, _, _ := splitURL(rawURL)
	suffix = rawURL[len(base):]
	if i := strings.Index(base, "://"); i >= 0 {
		start := i + 3
		j := strings.IndexByte(base[start:], '/')
		if j < 0 {
			return base, "", suffix
		}
		return base[:start+j], base[start+j:], suffix
	}
	return "", base, suffix
}

// ResolvePathParams replaces ":name" path segments with their values.
func ResolvePathParams(rawURL string, params []KeyValue) string {
	prefix, path, suffix := splitURLPath(rawURL)
	if path == "" {
		return rawURL
	}
	values := map[string]string{}
	for _, p := range params {
		values[p.Name] = p.Value
	}
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if strings.HasPrefix(segment, "::") {
			segments[i] = segment[1:]
			continue
		}
		if name, ok := strings.CutPrefix(segment, ":"); ok {
			if value, found := values[name]; found && value != "" {
				segments[i] = url.PathEscape(value)
			}
		}
	}
	return prefix + strings.Join(segments, "/") + suffix
}
