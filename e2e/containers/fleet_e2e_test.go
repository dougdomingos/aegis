//go:build e2e

// Package containers runs end-to-end tests against the real Aegis binaries. The suite
// builds one image containing both executables, boots the Orchestrator and a
// fleet of Sentinels on a fixed-subnet Docker network, and asserts on the
// machine registry, the container exit codes and the emitted log records.
package containers

import (
	"context"
	"io"
	"strings"
	"testing"
)

func TestFleetE2E_OrchestratorStart_RegistersConfiguredMachinesAsDisconnected(t *testing.T) {
	f := newFleet(t, 2)
	f.startOrchestrator(t)

	got := f.machines(t)
	for i := 0; i < 2; i++ {
		machine, ok := got[sentinelIP(i)]
		if !ok {
			t.Fatalf("machine %s is missing from the registry: %v", sentinelIP(i), got)
		}
		if machine.Name != machineName(i) {
			t.Errorf("machine %s name = %q, want %q", sentinelIP(i), machine.Name, machineName(i))
		}
		if machine.Status != "DISCONNECTED" {
			t.Errorf("machine %s status = %q, want DISCONNECTED", sentinelIP(i), machine.Status)
		}
	}
}

func TestFleetE2E_ValidLabKeys_FleetAuthenticatesFlipsConnectedAndStopsGracefully(t *testing.T) {
	f := newFleet(t, 3)
	orchestrator := f.startOrchestrator(t)

	sentinels := make([]*sentinelHandle, 3)
	for i := range sentinels {
		sentinels[i] = f.startSentinel(t, i, validLabKeyHex)
	}

	for _, s := range sentinels {
		s.waitForLog(t, "daemon running", readyTimeout)
	}

	f.waitForConnected(t, []string{sentinelIP(0), sentinelIP(1), sentinelIP(2)}, readyTimeout)

	for i, s := range sentinels {
		output := s.logs(t)
		for _, want := range []string{
			"configuration loaded",
			"machine identity detected",
			"machine authenticated",
			"machine=" + machineName(i),
		} {
			if !strings.Contains(output, want) {
				t.Errorf("sentinel %s output is missing record %q;\nlogs:\n%s", s.ip, want, output)
			}
		}

		assertNoSecrets(t, output)

		if code := s.stopAndExitCode(t); code != 0 {
			t.Errorf("sentinel %s exit code = %d, want 0;\nlogs:\n%s", s.ip, code, s.logs(t))
		}

		stopped := s.logs(t)
		if !strings.Contains(stopped, "daemon stopping") {
			t.Errorf("sentinel %s output is missing the daemon stopping record;\nlogs:\n%s", s.ip, stopped)
		}
		if strings.Contains(stopped, "forcing exit") {
			t.Errorf("sentinel %s output contains an unexpected forced exit record;\nlogs:\n%s", s.ip, stopped)
		}
	}

	reader, err := orchestrator.Logs(context.Background())
	if err != nil {
		t.Fatalf("failed to read the orchestrator logs: %v", err)
	}
	defer reader.Close()

	out, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("failed to read the orchestrator logs: %v", err)
	}

	assertNoSecrets(t, string(out))
}

func TestFleetE2E_WrongLabKey_SentinelExitsRejectedWhileFleetStaysConnected(t *testing.T) {
	f := newFleet(t, 3)
	f.startOrchestrator(t)

	valid := make([]*sentinelHandle, 2)
	for i := range valid {
		valid[i] = f.startSentinel(t, i, validLabKeyHex)
	}

	f.waitForConnected(t, []string{sentinelIP(0), sentinelIP(1)}, readyTimeout)

	rejected := f.startSentinel(t, 2, wrongLabKeyHex)
	rejected.waitForExitCode(t, 1, readyTimeout)

	output := rejected.logs(t)
	if !strings.Contains(output, "authentication rejected by the orchestrator") {
		t.Errorf("rejected sentinel output is missing the rejection error;\nlogs:\n%s", output)
	}

	assertNoSecrets(t, output)

	got := f.machines(t)
	for _, ip := range []string{sentinelIP(0), sentinelIP(1)} {
		if got[ip].Status != "CONNECTED" {
			t.Errorf("machine %s status = %q, want CONNECTED", ip, got[ip].Status)
		}
	}

	if got[sentinelIP(2)].Status != "DISCONNECTED" {
		t.Errorf("machine %s status = %q, want DISCONNECTED", sentinelIP(2), got[sentinelIP(2)].Status)
	}
}

func TestFleetE2E_SentinelWithUntrustedCA_ExitsWithoutAuthenticating(t *testing.T) {
	f := newFleet(t, 1)
	f.startOrchestrator(t)

	untrusted := f.startSentinel(t, 0, validLabKeyHex, sentinelOptions{caPEM: otherTLS.CAPEM})
	untrusted.waitForExitCode(t, 1, readyTimeout)

	output := untrusted.logs(t)
	if !strings.Contains(output, "certificate signed by unknown authority") {
		t.Errorf("untrusted sentinel output is missing the x509 error;\nlogs:\n%s", output)
	}

	assertNoSecrets(t, output)

	if got := f.machines(t)[sentinelIP(0)].Status; got == "CONNECTED" {
		t.Errorf("machine %s status = %q, want not CONNECTED", sentinelIP(0), got)
	}
}
