package cache

import (
	"net/http"
	"sort"
	"strings"
)

// GenerateKey creates a normalised cache key from an HTTP request.
//
// The key format is:
//
//	METHOD:host:path:sorted_query_params
//
// Host is lowercased, query parameters are sorted lexicographically, and
// trailing slashes are removed from the path so that logically equivalent
// requests always produce the same key.
func GenerateKey(r *http.Request) string {
	return GenerateKeyWithOptions(r, KeyOptions{
		IncludeQueryParams: true,
	})
}

// KeyOptions controls how a cache key is derived from an HTTP request.
type KeyOptions struct {
	// IncludeQueryParams determines whether query parameters are part of the
	// cache key. When false, all query parameters are ignored.
	IncludeQueryParams bool

	// ExcludeParams lists query parameter names that should be omitted from
	// the cache key (e.g. tracking parameters like "utm_source").
	ExcludeParams []string

	// IncludeHeaders lists request header names whose values should be
	// incorporated into the cache key (e.g. "Accept-Encoding"). This is
	// useful for Vary-aware caching.
	IncludeHeaders []string
}

// GenerateKeyWithOptions creates a normalised cache key using the provided
// [KeyOptions].
func GenerateKeyWithOptions(r *http.Request, opts KeyOptions) string {
	var b strings.Builder

	// Method.
	b.WriteString(r.Method)
	b.WriteByte(':')

	// Host – always lowercase.
	host := strings.ToLower(r.Host)
	if host == "" {
		host = strings.ToLower(r.URL.Host)
	}
	b.WriteString(host)
	b.WriteByte(':')

	// Path – strip trailing slash for normalisation (but keep root "/").
	path := r.URL.Path
	if len(path) > 1 {
		path = strings.TrimRight(path, "/")
	}
	b.WriteString(path)

	// Query parameters.
	if opts.IncludeQueryParams {
		query := r.URL.Query()
		if len(query) > 0 {
			// Build exclude set for O(1) lookups.
			excludeSet := make(map[string]struct{}, len(opts.ExcludeParams))
			for _, p := range opts.ExcludeParams {
				excludeSet[p] = struct{}{}
			}

			// Collect and sort parameter keys.
			keys := make([]string, 0, len(query))
			for k := range query {
				if _, excluded := excludeSet[k]; excluded {
					continue
				}
				keys = append(keys, k)
			}
			sort.Strings(keys)

			if len(keys) > 0 {
				b.WriteByte('?')
				for i, k := range keys {
					if i > 0 {
						b.WriteByte('&')
					}
					values := query[k]
					sort.Strings(values)
					for j, v := range values {
						if j > 0 {
							b.WriteByte('&')
						}
						b.WriteString(k)
						b.WriteByte('=')
						b.WriteString(v)
					}
				}
			}
		}
	}

	// Vary-style header inclusion.
	if len(opts.IncludeHeaders) > 0 {
		// Sort header names for determinism.
		hdrs := make([]string, len(opts.IncludeHeaders))
		copy(hdrs, opts.IncludeHeaders)
		sort.Strings(hdrs)

		b.WriteByte('#')
		for i, h := range hdrs {
			if i > 0 {
				b.WriteByte(';')
			}
			b.WriteString(strings.ToLower(h))
			b.WriteByte('=')
			b.WriteString(r.Header.Get(h))
		}
	}

	return b.String()
}
