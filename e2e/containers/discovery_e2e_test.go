//go:build e2e

package containers

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"dougdomingos.com/aegis/internal/common/schemas"
	"github.com/testcontainers/testcontainers-go"
	tcnetwork "github.com/testcontainers/testcontainers-go/network"
)

const (
	// discoverySiteHost is the whitelisted site, whose page references an
	// asset hosted on discoveryCDNHost.
	discoverySiteHost = "site.test"

	// discoveryCDNHost is the third-party host the discovery must find.
	discoveryCDNHost = "cdn.test"

	// discoveryTimeout bounds how long a discovery run may take to succeed.
	discoveryTimeout = 60 * time.Second

	// discoverySiteHTML is the page served by the whitelisted site.
	discoverySiteHTML = `<!doctype html><html><head>` +
		`<link rel="stylesheet" href="http://cdn.test/style.css">` +
		`</head><body>site</body></html>`
)

// startWebContainer boots an nginx container on the fleet network answering
// to the given alias and serving the given files from its web root.
func (f *fleet) startWebContainer(t *testing.T, alias string, files ...testcontainers.ContainerFile) {
	t.Helper()

	c, err := testcontainers.Run(context.Background(), "nginx:alpine",
		testcontainers.WithFiles(files...),
		tcnetwork.WithNetwork([]string{alias}, f.network),
	)
	if err != nil {
		t.Fatalf("failed to start the %s web container: %v", alias, err)
	}

	t.Cleanup(func() {
		if err := c.Terminate(context.Background()); err != nil {
			t.Errorf("failed to terminate the %s web container: %v", alias, err)
		}
	})
}

// derivedOf fetches the discovery state and derived rules of a rule.
func (f *fleet) derivedOf(t *testing.T, policyID int64, ruleID int) schemas.DerivedRulesOutputSchema {
	t.Helper()

	var out schemas.DerivedRulesOutputSchema
	f.doJSON(t, http.MethodGet, fmt.Sprintf("/policies/%d/rules/%d/derived", policyID, ruleID), nil, &out)

	return out
}

// waitForDiscovery polls the derived endpoint until the discovery run
// succeeded, failing the test on timeout.
func (f *fleet) waitForDiscovery(t *testing.T, policyID int64, ruleID int) schemas.DerivedRulesOutputSchema {
	t.Helper()

	var out schemas.DerivedRulesOutputSchema

	deadline := time.Now().Add(discoveryTimeout)
	for time.Now().Before(deadline) {
		out = f.derivedOf(t, policyID, ruleID)
		if out.Status == "SUCCEEDED" {
			return out
		}

		time.Sleep(time.Second)
	}

	t.Fatalf("discovery of rule %d never succeeded within %v; last state: %+v", ruleID, discoveryTimeout, out)

	return out
}

func TestDiscoveryE2E_WithWhitelistedSite_AllowsThirdPartyAssetHost(t *testing.T) {
	f := newFleet(t, 1)
	f.startWebContainer(t, discoverySiteHost,
		injectedFile("/usr/share/nginx/html/index.html", discoverySiteHTML))
	f.startWebContainer(t, discoveryCDNHost,
		injectedFile("/usr/share/nginx/html/style.css", "body{color:black}"))
	f.startOrchestrator(t, orchestratorOptions{env: map[string]string{
		"AEGIS_DISCOVERY_ENABLED":       "true",
		"AEGIS_DISCOVERY_ALLOW_PRIVATE": "true",
	}})

	sentinel := f.startSentinel(t, 0, validLabKeyHex)
	sentinel.waitForLog(t, "daemon running", readyTimeout)
	f.waitForConnected(t, []string{sentinel.ip}, readyTimeout)

	policy := f.createPolicy(t, "discovery-whitelist", "WHITELIST")
	rule := f.createRule(t, policy.ID, discoverySiteHost)

	group := f.createGroup(t, "lab1")
	f.linkMachine(t, group.Name, f.machineByIP(t, sentinel.ip).ID)
	f.linkPolicy(t, group.Name, policy.Name)
	f.waitForPropagation(t, sentinel.ip, "ACKED package", func(p schemas.PropagationOutputSchema) bool {
		return p.Kind == "PACKAGE" && p.Status == "ACKED" && p.PolicyName == policy.Name
	})

	derived := f.waitForDiscovery(t, policy.ID, int(rule.ID))

	var derivedID int64
	for _, d := range derived.Domains {
		if d.Value == discoveryCDNHost {
			derivedID = d.ID
		}
	}
	if derivedID == 0 {
		t.Fatalf("derived domains missing %s; got %+v", discoveryCDNHost, derived.Domains)
	}

	sentinel.waitForDig(t, discoveryCDNHost, "status: NOERROR")

	f.doJSON(t, http.MethodDelete,
		fmt.Sprintf("/policies/%d/rules/%d/derived/%d", policy.ID, rule.ID, derivedID), nil, nil)

	sentinel.waitForDig(t, discoveryCDNHost, "status: REFUSED")
}
