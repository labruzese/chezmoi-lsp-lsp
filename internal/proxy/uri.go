package proxy

import (
	"net/url"
	"path/filepath"
	"strings"
)

// uriKey normalises a file URI, because servers and clients escape them
// differently. Other URIs are returned unchanged.
func uriKey(uri string) string {
	if !strings.HasPrefix(uri, "file:") {
		return uri
	}
	u, err := url.Parse(uri)
	if err != nil {
		return uri
	}
	return "file://" + u.Path
}

// uriPath returns the file system path of a file URI, or "".
func uriPath(uri string) string {
	key := uriKey(uri)
	p, ok := strings.CutPrefix(key, "file://")
	if !ok {
		return ""
	}
	if len(p) > 2 && p[0] == '/' && p[2] == ':' { // Windows drive
		p = p[1:]
	}
	return filepath.FromSlash(p)
}

func pathURI(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// mapURIs replaces every string for which f returns true, including object
// keys as used by WorkspaceEdit.changes. It leaves "data" alone: that belongs
// to the server, which gets it back unmodified.
func mapURIs(v any, f func(string) (string, bool)) any {
	switch v := v.(type) {
	case string:
		if s, ok := f(v); ok {
			return s
		}
	case []any:
		for i := range v {
			v[i] = mapURIs(v[i], f)
		}
	case object:
		for k, e := range v {
			if k == "data" {
				continue
			}
			v[k] = mapURIs(e, f)
			if s, ok := f(k); ok && s != k {
				v[s] = v[k]
				delete(v, k)
			}
		}
	}
	return v
}
