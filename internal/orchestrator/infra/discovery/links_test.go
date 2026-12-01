package discovery_test

import (
	"net/url"
	"slices"
	"testing"

	"dougdomingos.com/aegis/internal/orchestrator/infra/discovery"
)

func TestDiscovery_SameSiteLinks_WithMixedHrefs_ReturnsSameSiteUpToLimit(t *testing.T) {
	// Arrange
	base, err := url.Parse("https://site.test/")
	if err != nil {
		t.Fatalf("failed to parse base URL: %v", err)
	}

	hrefs := []string{
		"/a",
		"https://www.site.test/b",
		"https://other.test/c",
		"mailto:x",
		"#top",
		"/a",
		"javascript:void(0)",
	}
	want := []string{"https://site.test/a", "https://www.site.test/b"}

	// Act
	got := discovery.SameSiteLinks("site.test", base, hrefs, 2)

	// Assert
	if !slices.Equal(got, want) {
		t.Errorf("SameSiteLinks() = %v, want %v", got, want)
	}
}
