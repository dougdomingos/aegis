//go:build e2e

package containers

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"dougdomingos.com/aegis/internal/common/schemas"
)

func TestAuthE2E_AnonymousRequest_CannotUnlinkPolicy(t *testing.T) {
	f, sentinel := startPropagatedFleet(t, 1)
	linkPolicyToMachine(t, f, sentinel, "exam")

	request, err := http.NewRequestWithContext(context.Background(), http.MethodDelete,
		f.orchestratorEndpoint(t)+"/groups/lab1/policy", nil)
	if err != nil {
		t.Fatalf("failed to build the anonymous request: %v", err)
	}

	response, err := hostHTTPClient.Do(request)
	if err != nil {
		t.Fatalf("the anonymous request failed: %v", err)
	}
	response.Body.Close()

	if response.StatusCode != http.StatusUnauthorized {
		t.Errorf("anonymous unlink status = %d, want %d", response.StatusCode, http.StatusUnauthorized)
	}

	var group schemas.GroupOutputSchema
	f.doJSON(t, http.MethodGet, fmt.Sprintf("/groups/%s", "lab1"), nil, &group)
	if group.PolicyName != "exam" {
		t.Errorf("group policy = %q, want %q after the rejected unlink", group.PolicyName, "exam")
	}

	if status := f.machines(t)[sentinel.ip].Status; status != "CONNECTED" {
		t.Errorf("sentinel status = %q, want CONNECTED", status)
	}
}
