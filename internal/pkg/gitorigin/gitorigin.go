// Package gitorigin extracts the public scheme://host origins of Agentre-hosted
// git repositories from the repository URLs the account server reports. The
// desktop ctl gateway and agentred both put them into the git-credential reply,
// so the credential helper recognizes a public origin that differs from the
// login server address.
package gitorigin

import (
	"net/url"
	"strings"
)

// PublicOrigins returns the de-duplicated http(s) scheme://host origins of the
// given repository URLs, in input order. Relative URLs (a server without a
// public_url) yield nothing: an origin is never invented.
func PublicOrigins(repoURLs []string) []string {
	seen := make(map[string]struct{}, len(repoURLs))
	out := make([]string, 0, len(repoURLs))
	for _, raw := range repoURLs {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u.Host == "" {
			continue
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			continue
		}
		origin := scheme + "://" + u.Host
		key := strings.ToLower(origin)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, origin)
	}
	return out
}
