package connectiondiag

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"pairshell/internal/remote"
	"pairshell/internal/transport"
)

func TestNetworkEvidenceSurvivesLogRetentionAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network.json")
	store, _ := New(path)
	id := store.Begin("merchant")
	store.Record(id, remote.ConnectionEvent{Stage: "network.netcheck.result", Role: "customer", Peer: true, Details: map[string]any{"udp": false}})
	for range maxEvents + 10 {
		store.Record(id, remote.ConnectionEvent{Stage: "network.probe", Role: "merchant", Details: map[string]any{"probe_path": "relay"}})
	}
	store.Record(id, remote.ConnectionEvent{Stage: "network.probe", Role: "merchant", Details: map[string]any{"probe_path": "direct"}})
	store.Finish(id, "ended", "")
	reloaded, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := reloaded.Snapshot()
	run := snapshot.Runs[0]
	if len(run.NetworkEvents) != 2 || run.EventsDropped == 0 {
		t.Fatalf("missing bounded summaries: %+v", run.NetworkEvents)
	}
	if run.NetworkEvents[0].Role != "customer" || !run.NetworkEvents[0].Peer || run.NetworkEvents[0].Details["udp"] != false || run.NetworkEvents[1].Details["probe_path"] != "direct" {
		t.Fatal("source or latest network evidence was lost")
	}
	run.NetworkEvents[0].Details["udp"] = true
	if reloaded.Snapshot().Runs[0].NetworkEvents[0].Details["udp"] != false {
		t.Fatal("network summary snapshot aliases stored evidence")
	}
}

func TestStorePersistsConnectionEvidenceAndMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "diagnostics.json")
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetMode("turn-tcp"); err != nil {
		t.Fatal(err)
	}
	id := s.Begin("merchant")
	s.Record(id, remote.ConnectionEvent{Stage: "ssh.connected", Backend: "webrtc", Mode: "turn-tcp", Message: "SSH ready"})
	s.Sample(id, transport.RouteStatus{Selected: "relay", RTTMillis: 222, Relay: transport.PathStatus{Available: true, RTTMillis: 222}})
	if err := s.Note(id, "公网 TCP 中继稳定，待复测 TLS"); err != nil {
		t.Fatal(err)
	}
	s.Finish(id, "ended", "")
	reloaded, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := reloaded.Snapshot()
	if snapshot.Mode != "turn-tcp" || snapshot.StorageError != "" || len(snapshot.Runs) != 1 {
		t.Fatalf("snapshot: %+v", snapshot)
	}
	run := snapshot.Runs[0]
	if run.ID != id || run.Mode != "turn-tcp" || run.State != "ended" || run.Ended == nil || run.OS == "" || run.Arch == "" || run.GoVersion == "" {
		t.Fatalf("run: %+v", run)
	}
	if len(run.Events) != 1 || run.Events[0].Stage != "ssh.connected" || len(run.Samples) != 1 || run.Samples[0].RTTMillis != 222 || len(run.Issues) != 1 {
		t.Fatalf("missing evidence: %+v", run)
	}
	if snapshot.Runs[0].Samples[0].At.IsZero() || snapshot.Runs[0].Events[0].At.IsZero() {
		t.Fatal("missing event time")
	}
	// Returned snapshots are independent, including their nested slices and times.
	snapshot.Runs[0].Events[0].Message = "changed"
	snapshot.Runs[0].Samples[0].RTTMillis = 1
	snapshot.Runs[0].Issues[0].Note = "changed"
	*snapshot.Runs[0].Ended = time.Time{}
	fresh := reloaded.Snapshot().Runs[0]
	if fresh.Events[0].Message == "changed" || fresh.Samples[0].RTTMillis != 222 || fresh.Issues[0].Note == "changed" || fresh.Ended.IsZero() {
		t.Fatal("snapshot aliases store")
	}
}

func TestStoreBoundsAndFirstFinalResult(t *testing.T) {
	s, _ := New("")
	first := s.Begin("customer")
	for range maxRuns + 5 {
		s.Begin("merchant")
	}
	if err := s.Note(first, "expired run"); err == nil {
		t.Fatal("evicted run retained")
	}
	id := s.Snapshot().Runs[0].ID
	for i := range maxEvents + 10 {
		s.Record(id, remote.ConnectionEvent{Stage: "stage", Message: strings.Repeat("中", 1000), Error: strings.Repeat("e", 2000), Backend: "webrtc", Mode: "auto", At: time.Unix(int64(i), 0)})
	}
	for range maxSamples + 10 {
		s.Sample(id, transport.RouteStatus{Selected: "direct", RTTMillis: 3})
	}
	for range maxIssues + 5 {
		if err := s.Note(id, "网络变化后待复测"); err != nil {
			t.Fatal(err)
		}
	}
	s.Record(id, remote.ConnectionEvent{Stage: "ssh.connected"})
	if s.Snapshot().Runs[0].State != "connected" {
		t.Fatal("connected event did not update state")
	}
	s.Finish(id, "error", "initial failure")
	s.Finish(id, "ended", "overwritten")
	s.Record(id, remote.ConnectionEvent{Stage: "ssh.connected"})
	s.Sample(id, transport.RouteStatus{Selected: "relay"})
	snapshot := s.Snapshot()
	run := snapshot.Runs[0]
	if len(snapshot.Runs) != maxRuns || len(run.Events) != maxEvents || len(run.Samples) != maxSamples || len(run.Issues) != maxIssues {
		t.Fatalf("bounds: runs %d events %d samples %d issues %d", len(snapshot.Runs), len(run.Events), len(run.Samples), len(run.Issues))
	}
	if len(run.Events[0].Message) > 512 || len(run.Events[0].Error) > 1024 || run.State != "error" || run.Failure != "initial failure" || run.Events[len(run.Events)-1].Stage != "ssh.connected" {
		t.Fatalf("first terminal result or caps lost: %+v", run)
	}
	if run.EventsDropped != 11 || run.SamplesDropped != 10 || run.IssuesDropped != 5 {
		t.Fatalf("missing retention counters: %+v", run)
	}
}

func TestStoreClonesNestedEventDetails(t *testing.T) {
	s, _ := New("")
	id := s.Begin("merchant")
	details := map[string]any{"elapsed_ms": 12, "nested": map[string]any{"route": "direct"}, "list": []any{"original"}}
	s.Record(id, remote.ConnectionEvent{Stage: "transport.connected", Details: details})
	details["nested"].(map[string]any)["route"] = "changed"
	details["list"].([]any)[0] = "changed"
	snapshot := s.Snapshot()
	event := snapshot.Runs[0].Events[0]
	if event.Details["nested"].(map[string]any)["route"] != "direct" || event.Details["list"].([]any)[0] != "original" {
		t.Fatal("Record retained caller details")
	}
	event.Details["nested"].(map[string]any)["route"] = "snapshot change"
	if s.Snapshot().Runs[0].Events[0].Details["nested"].(map[string]any)["route"] != "direct" {
		t.Fatal("Snapshot retained nested details")
	}
	s.Record(id, remote.ConnectionEvent{Stage: "oversized", Details: map[string]any{"large": strings.Repeat("x", 5000)}})
	if s.Snapshot().Runs[0].Events[1].Details["omitted"] == nil {
		t.Fatal("oversized details not bounded and explained")
	}
}

func TestStoreBadLoadKeepsMemoryUsableWithoutOverwriting(t *testing.T) {
	for _, payload := range []string{"broken", `{"version":1,"mode":"unknown","runs":[]}`, `{"version":1,"mode":"auto","runs":[]} {}`, `{"version":1,"mode":"auto","runs":[],"extra":true}`} {
		t.Run(payload, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "diagnostics.json")
			if err := os.WriteFile(path, []byte(payload), 0600); err != nil {
				t.Fatal(err)
			}
			s, err := New(path)
			if err == nil || s == nil || s.Snapshot().StorageError == "" {
				t.Fatal("bad load silently accepted")
			}
			id := s.Begin("merchant")
			s.Record(id, remote.ConnectionEvent{Stage: "ssh.connected"})
			if err := s.Note(id, "内存中仍可记录"); err == nil {
				t.Fatal("disabled persistence not reported")
			}
			if len(s.Snapshot().Runs) != 1 {
				t.Fatal("memory store unavailable")
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != payload {
				t.Fatalf("damaged file overwritten: %q %v", data, err)
			}
		})
	}
}

func TestStoreRejectsInvalidInputsAndFileTypes(t *testing.T) {
	s, _ := New("")
	if err := s.SetMode("invalid"); err == nil || s.Mode() != "auto" {
		t.Fatal("invalid mode accepted")
	}
	id := s.Begin("customer")
	for _, note := range []string{"", strings.Repeat("字", 4001), string([]byte{0xff})} {
		if err := s.Note(id, note); err == nil {
			t.Fatal("invalid note accepted")
		}
	}
	if err := s.Note("../bad", "note"); err == nil {
		t.Fatal("unknown id accepted")
	}
	dir := t.TempDir()
	if store, err := New(dir); err == nil || store == nil || store.Snapshot().StorageError == "" {
		t.Fatal("directory accepted as diagnostic file")
	}
	path := filepath.Join(t.TempDir(), "oversized.json")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxBytes + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := New(path); err == nil {
		t.Fatal("oversized file accepted")
	}
}

func TestStoreWriteFailuresRemainVisibleAndCanRecover(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocker, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := New(filepath.Join(blocker, "diagnostics.json"))
	// ENOTDIR may already be returned while loading; this is also an honest
	// nonpersistent memory store and must not prevent the main app starting.
	if s == nil {
		t.Fatal("missing usable store")
	}
	if err == nil {
		s.Begin("merchant")
		if s.Snapshot().StorageError == "" {
			t.Fatal("write error hidden")
		}
	} else if s.Snapshot().StorageError == "" {
		t.Fatal("load error hidden")
	}
	// A target replaced by a directory after loading must never be overwritten.
	path := filepath.Join(dir, "later.json")
	other, _ := New(path)
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := other.SetMode("webrtc"); err == nil || other.Snapshot().StorageError == "" {
		t.Fatal("invalid write target accepted")
	}
}

func TestStoreRestoresInterruptedConnectionAsCanceled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "diagnostics.json")
	s, _ := New(path)
	id := s.Begin("merchant")
	s.Record(id, remote.ConnectionEvent{Stage: "ssh.connected"})
	restored, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	run := restored.Snapshot().Runs[0]
	if run.State != "canceled" || run.Ended == nil || run.Events[len(run.Events)-1].Stage != "diagnostics.interrupted" {
		t.Fatalf("interrupted run: %+v", run)
	}
}

func TestStoreConcurrentSnapshotsAndUpdates(t *testing.T) {
	s, _ := New("")
	id := s.Begin("merchant")
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 40 {
				s.Record(id, remote.ConnectionEvent{Stage: "transport.sample", Message: "probe"})
				s.Sample(id, transport.RouteStatus{Selected: "direct", RTTMillis: 5})
				if _, err := json.Marshal(s.Snapshot()); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	if got := s.Snapshot(); len(got.Runs) != 1 || len(got.Runs[0].Events) != maxEvents || len(got.Runs[0].Samples) != maxSamples {
		t.Fatal("concurrent update lost or exceeded evidence")
	}
}

func TestBeginWithModeCapturesRecordedPreference(t *testing.T) {
	s, _ := New("")
	if err := s.SetMode("turn-tcp"); err != nil {
		t.Fatal(err)
	}
	id, mode := s.BeginWithMode("merchant")
	if err := s.SetMode("webrtc-direct"); err != nil {
		t.Fatal(err)
	}
	if mode != "turn-tcp" {
		t.Fatalf("captured mode %q", mode)
	}
	for _, run := range s.Snapshot().Runs {
		if run.ID == id && run.Mode != mode {
			t.Fatal("effective mode differs from recorded mode")
		}
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 100 {
			s.SetMode("tailcat")
			s.SetMode("webrtc")
		}
	}()
	for range 100 {
		id, mode := s.BeginWithMode("customer")
		for _, run := range s.Snapshot().Runs {
			if run.ID == id && run.Mode != mode {
				t.Fatal("concurrent mode change split capture")
			}
		}
	}
	wg.Wait()
}
