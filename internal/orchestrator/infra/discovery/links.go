package discovery

import (
	"net/url"
	"strings"

	"dougdomingos.com/aegis/internal/common/rules"
)

// SameSiteLinks resolves hrefs against base and returns, in document order,
// the distinct http(s) links whose host is domain or one of its subdomains.
// Fragments are dropped, the base page itself is skipped, and at most limit
// links are returned.
func SameSiteLinks(domain string, base *url.URL, hrefs []string, limit int) []string {
	if limit <= 0 {
		return nil
	}

	self := withoutFragment(*base).String()
	seen := map[string]struct{}{self: {}}
	links := make([]string, 0, limit)

	for _, href := range hrefs {
		link, err := base.Parse(strings.TrimSpace(href))
		if err != nil {
			continue
		}

		if link.Scheme != "http" && link.Scheme != "https" {
			continue
		}

		if !rules.CoversDomain(domain, link.Hostname()) {
			continue
		}

		key := withoutFragment(*link).String()
		if _, dup := seen[key]; dup {
			continue
		}

		seen[key] = struct{}{}
		links = append(links, key)

		if len(links) == limit {
			break
		}
	}

	return links
}

// withoutFragment returns u with its fragment removed.
func withoutFragment(u url.URL) *url.URL {
	u.Fragment = ""
	u.RawFragment = ""

	return &u
}
