package connectiondiag

import (
	"path/filepath"
	"testing"

	"pairshell/internal/remote"
)

func TestProbeSummarySurvivesRetentionAndDoesNotAlias(t *testing.T) {
	s, _ := New("")
	id := s.Begin("merchant")
	for _, mode := range []string{"tailcat", "webrtc-direct", "turn-udp", "turn-tcp", "turn-tls", "easytier"} {
		s.Record(id, remote.ConnectionEvent{Stage: "probe.sample", Backend: mode, Details: map[string]any{"probe_mode": mode, "state": "connected", "rtt_ms": 4.5}})
	}
	for range maxEvents + 1 {
		s.Record(id, remote.ConnectionEvent{Stage: "network.probe"})
	}
	run := s.Snapshot().Runs[0]
	if len(run.Probes) != 6 {
		t.Fatalf("lost live probe summaries: %d", len(run.Probes))
	}
	run.Probes[0].Details["state"] = "error"
	if s.Snapshot().Runs[0].Probes[0].Details["state"] != "connected" {
		t.Fatal("snapshot aliases probe state")
	}
	s.Record(id, remote.ConnectionEvent{Stage: "probe.sample", Details: map[string]any{"probe_mode": "tailcat", "state": "connected", "rtt_ms": 8.2}})
	if got := s.Snapshot().Runs[0].Probes; len(got) != 6 || got[0].Details["rtt_ms"] != 8.2 {
		t.Fatalf("latest sample not replaced: %+v", got)
	}
}

func TestProbeSummariesStopOnFinishAndInterruptedReload(t *testing.T) {
	for _, interrupted := range []bool{false, true} {
		t.Run(map[bool]string{true: "interrupted", false: "finished"}[interrupted], func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "diagnostics.json")
			s, _ := New(file)
			id := s.Begin("merchant")
			s.Record(id, remote.ConnectionEvent{Stage: "probe.state", Details: map[string]any{"probe_mode": "easytier", "state": "connected", "samples": 3}})
			s.Record(id, remote.ConnectionEvent{Stage: "probe.state", Details: map[string]any{"probe_mode": "turn-tls", "state": "unavailable", "error_code": "turn_not_configured"}})
			if !interrupted {
				s.Finish(id, "ended", "")
			}
			reloaded, err := New(file)
			if err != nil {
				t.Fatal(err)
			}
			probes := reloaded.Snapshot().Runs[0].Probes
			if len(probes) != 2 || probes[0].Details["state"] != "stopped" || probes[1].Details["state"] != "unavailable" {
				t.Fatalf("ended session retains false running state: %+v", probes)
			}
		})
	}
}
