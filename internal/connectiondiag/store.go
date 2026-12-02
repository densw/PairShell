// Package connectiondiag keeps bounded, private connection diagnostic records.
package connectiondiag

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"pairshell/internal/remote"
	"pairshell/internal/securefile"
	"pairshell/internal/transport"
)

const (
	maxRuns             = 30
	maxEvents           = 256
	maxNetworkSummaries = 64
	maxSamples          = 300
	maxIssues           = 20
	maxBytes            = 8 << 20
)

type Sample struct {
	At time.Time `json:"at"`
	transport.RouteStatus
}

type Issue struct {
	At   time.Time `json:"at"`
	Note string    `json:"note"`
}

type Run struct {
	ID             string                   `json:"id"`
	Started        time.Time                `json:"started"`
	Ended          *time.Time               `json:"ended,omitempty"`
	Role           string                   `json:"role"`
	Mode           string                   `json:"mode"`
	State          string                   `json:"state"`
	Events         []remote.ConnectionEvent `json:"events"`
	NetworkEvents  []remote.ConnectionEvent `json:"network_events,omitempty"`
	Probes         []remote.ConnectionEvent `json:"probes,omitempty"`
	Samples        []Sample                 `json:"samples"`
	Issues         []Issue                  `json:"issues"`
	Failure        string                   `json:"failure,omitempty"`
	OS             string                   `json:"os"`
	Arch           string                   `json:"arch"`
	GoVersion      string                   `json:"go_version"`
	EventsDropped  int                      `json:"events_dropped,omitempty"`
	SamplesDropped int                      `json:"samples_dropped,omitempty"`
	IssuesDropped  int                      `json:"issues_dropped,omitempty"`
}

type Snapshot struct {
	Mode         string `json:"mode"`
	Runs         []Run  `json:"runs"`
	StorageError string `json:"storage_error,omitempty"`
}

type diskData struct {
	Version int    `json:"version"`
	Mode    string `json:"mode"`
	Runs    []Run  `json:"runs"`
}

type Store struct {
	mu           sync.Mutex
	path         string
	mode         string
	runs         []Run
	storageError string
	disabled     bool
	lastSave     time.Time
}

// New always returns a usable memory store. A load error disables persistence
// so later connections cannot silently overwrite a damaged diagnostic file.
func New(path string) (*Store, error) {
	s := &Store{mode: "auto", runs: []Run{}}
	if path == "" {
		return s, nil
	}
	abs, err := filepath.Abs(path)
	if err == nil {
		s.path = abs
		err = s.load()
	}
	if err != nil {
		s.disabled = true
		s.storageError = "诊断记录无法读取，当前仅保存在内存中：" + err.Error()
	}
	return s, err
}

func validMode(mode string) bool {
	switch mode {
	case "auto", "tailcat", "webrtc", "webrtc-direct", "turn-udp", "turn-tcp", "turn-tls":
		return true
	}
	return false
}

func (s *Store) load() error {
	info, err := os.Lstat(s.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return errors.New("诊断文件类型或大小无效")
	}
	f, err := os.Open(s.path)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxBytes {
		return errors.New("诊断文件超过8MiB")
	}
	var saved diskData
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var extra any
	if dec.Decode(&saved) != nil || dec.Decode(&extra) != io.EOF || saved.Version != 1 || !validMode(saved.Mode) || len(saved.Runs) > maxRuns {
		return errors.New("诊断文件内容无效")
	}
	ids := map[string]bool{}
	for i := range saved.Runs {
		run := &saved.Runs[i]
		id, err := hex.DecodeString(run.ID)
		if err != nil || len(id) != 16 || ids[run.ID] || run.Started.IsZero() || !validMode(run.Mode) || len(run.Events) > maxEvents || len(run.NetworkEvents) > maxNetworkSummaries || len(run.Probes) > 6 || len(run.Samples) > maxSamples || len(run.Issues) > maxIssues {
			return errors.New("诊断连接记录无效")
		}
		ids[run.ID] = true
		for _, issue := range run.Issues {
			if !utf8.ValidString(issue.Note) || utf8.RuneCountInString(issue.Note) > 4000 {
				return errors.New("诊断备注无效")
			}
		}
		for i := range run.Events {
			run.Events[i].Details = cloneDetails(run.Events[i].Details)
		}
		for i := range run.NetworkEvents {
			if !strings.HasPrefix(run.NetworkEvents[i].Stage, "network.") {
				return errors.New("网络诊断摘要无效")
			}
			run.NetworkEvents[i].Details = cloneDetails(run.NetworkEvents[i].Details)
		}
		seenProbes := map[string]bool{}
		for i := range run.Probes {
			event := &run.Probes[i]
			mode, _ := event.Details["probe_mode"].(string)
			if !validProbeMode(mode) || seenProbes[mode] || (event.Stage != "probe.sample" && event.Stage != "probe.state") {
				return errors.New("并行通道诊断摘要无效")
			}
			seenProbes[mode] = true
			event.Details = cloneDetails(event.Details)
		}
		if run.Ended == nil {
			now := time.Now().UTC()
			run.Ended = &now
			run.State = "canceled"
			if len(run.Events) == maxEvents {
				run.EventsDropped++
			}
			run.Events = appendBounded(run.Events, remote.ConnectionEvent{At: now, Stage: "diagnostics.interrupted", Mode: run.Mode, Message: "应用退出前未记录连接结束"}, maxEvents)
		}
		if run.Ended != nil {
			stopProbeSummaries(run)
		}
	}
	s.mode, s.runs = saved.Mode, saved.Runs
	if s.runs == nil {
		s.runs = []Run{}
	}
	return nil
}

func (s *Store) Mode() string { s.mu.Lock(); defer s.mu.Unlock(); return s.mode }

func (s *Store) SetMode(mode string) error {
	if !validMode(mode) {
		return errors.New("不支持的连接测试方案")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mode = mode
	return s.saveLocked()
}

func (s *Store) Begin(role string) string {
	id, _ := s.BeginWithMode(role)
	return id
}

// BeginWithMode captures the recorded and effective test mode atomically so a
// concurrent preference change can only affect the following connection.
func (s *Store) BeginWithMode(role string) (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		panic(err)
	}
	id := hex.EncodeToString(nonce[:])
	run := Run{ID: id, Started: time.Now().UTC(), Role: trim(role, 32), Mode: s.mode, State: "pairing", OS: runtime.GOOS, Arch: runtime.GOARCH, GoVersion: runtime.Version(), Events: []remote.ConnectionEvent{}, Samples: []Sample{}, Issues: []Issue{}}
	s.runs = append([]Run{run}, s.runs...)
	if len(s.runs) > maxRuns {
		s.runs = s.runs[:maxRuns]
	}
	s.saveLocked()
	return id, run.Mode
}

func (s *Store) findLocked(id string) *Run {
	for i := range s.runs {
		if s.runs[i].ID == id {
			return &s.runs[i]
		}
	}
	return nil
}

func (s *Store) Record(id string, event remote.ConnectionEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run := s.findLocked(id)
	if run == nil || run.Ended != nil {
		return
	}
	if event.At.IsZero() {
		event.At = time.Now().UTC()
	}
	event.Stage, event.Backend, event.Mode = trim(event.Stage, 80), trim(event.Backend, 32), trim(event.Mode, 32)
	event.Role = trim(event.Role, 32)
	event.Message, event.Error = trim(event.Message, 512), trim(event.Error, 1024)
	event.Details = cloneDetails(event.Details)
	if event.Stage == "probe.state" || event.Stage == "probe.sample" {
		mode, _ := event.Details["probe_mode"].(string)
		if !validProbeMode(mode) {
			return
		}
		updated := false
		for i := range run.Probes {
			if run.Probes[i].Details["probe_mode"] == mode {
				merged := cloneDetails(run.Probes[i].Details)
				for key, value := range event.Details {
					merged[key] = value
				}
				event.Details = merged
				run.Probes[i] = event
				updated = true
				break
			}
		}
		if !updated {
			run.Probes = append(run.Probes, event)
		}
		// Keep high-frequency samples out of the phase log, and avoid rewriting
		// the complete private journal on every two-second sample of six probes.
		if event.Stage == "probe.sample" {
			if time.Since(s.lastSave) >= 10*time.Second {
				s.saveLocked()
			}
			return
		}
	}
	if len(run.Events) == maxEvents {
		run.EventsDropped++
	}
	run.Events = appendBounded(run.Events, event, maxEvents)
	// Preserve the latest evidence for each endpoint and observation category
	// even when a long session's chronological log reaches its retention limit.
	if strings.HasPrefix(event.Stage, "network.") {
		updated := false
		for i := range run.NetworkEvents {
			if run.NetworkEvents[i].Role == event.Role && run.NetworkEvents[i].Stage == event.Stage {
				run.NetworkEvents[i] = event
				updated = true
				break
			}
		}
		if !updated {
			run.NetworkEvents = appendBounded(run.NetworkEvents, event, maxNetworkSummaries)
		}
	}
	if event.Stage == "ssh.connected" || event.Stage == "transport.connected" || event.Stage == "transport.tailcat.connected" || event.Stage == "transport.webrtc.connected" {
		run.State = "connected"
	}
	s.saveLocked()
}

func (s *Store) Sample(id string, route transport.RouteStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run := s.findLocked(id)
	if run == nil || run.Ended != nil {
		return
	}
	route.Selected = trim(route.Selected, 32)
	if len(run.Samples) == maxSamples {
		run.SamplesDropped++
	}
	run.Samples = appendBounded(run.Samples, Sample{At: time.Now().UTC(), RouteStatus: route}, maxSamples)
	if time.Since(s.lastSave) >= 10*time.Second {
		s.saveLocked()
	}
}

func (s *Store) Finish(id, state, failure string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run := s.findLocked(id)
	if run == nil || run.Ended != nil {
		return
	}
	if state != "error" && state != "canceled" && state != "ended" {
		state = "ended"
	}
	now := time.Now().UTC()
	run.Ended, run.State, run.Failure = &now, state, trim(failure, 1024)
	stopProbeSummaries(run)
	s.saveLocked()
}

func (s *Store) Note(id, note string) error {
	note = strings.TrimSpace(note)
	if note == "" || !utf8.ValidString(note) || utf8.RuneCountInString(note) > 4000 {
		return errors.New("问题备注应为1到4000字")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	run := s.findLocked(id)
	if run == nil {
		return errors.New("连接记录不存在")
	}
	if len(run.Issues) == maxIssues {
		run.IssuesDropped++
	}
	run.Issues = appendBounded(run.Issues, Issue{At: time.Now().UTC(), Note: note}, maxIssues)
	return s.saveLocked()
}

func (s *Store) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := Snapshot{Mode: s.mode, Runs: make([]Run, len(s.runs)), StorageError: s.storageError}
	for i, run := range s.runs {
		result.Runs[i] = run
		result.Runs[i].Events = append([]remote.ConnectionEvent{}, run.Events...)
		for j := range result.Runs[i].Events {
			result.Runs[i].Events[j].Details = cloneDetails(run.Events[j].Details)
		}
		result.Runs[i].NetworkEvents = append([]remote.ConnectionEvent{}, run.NetworkEvents...)
		for j := range result.Runs[i].NetworkEvents {
			result.Runs[i].NetworkEvents[j].Details = cloneDetails(run.NetworkEvents[j].Details)
		}
		result.Runs[i].Probes = append([]remote.ConnectionEvent{}, run.Probes...)
		for j := range result.Runs[i].Probes {
			result.Runs[i].Probes[j].Details = cloneDetails(run.Probes[j].Details)
		}
		result.Runs[i].Samples = append([]Sample{}, run.Samples...)
		result.Runs[i].Issues = append([]Issue{}, run.Issues...)
		if run.Ended != nil {
			ended := *run.Ended
			result.Runs[i].Ended = &ended
		}
	}
	return result
}

func validProbeMode(mode string) bool {
	switch mode {
	case "tailcat", "webrtc-direct", "turn-udp", "turn-tcp", "turn-tls", "easytier":
		return true
	}
	return false
}

func stopProbeSummaries(run *Run) {
	for i := range run.Probes {
		details := run.Probes[i].Details
		if state := details["state"]; state == "connecting" || state == "connected" || state == "testing" {
			details["state"] = "stopped"
		}
	}
}

func (s *Store) saveLocked() (err error) {
	if s.disabled {
		return errors.New(s.storageError)
	}
	if s.path == "" {
		return nil
	}
	// Throttle periodic sample retries even when a disk write is failing.
	s.lastSave = time.Now()
	defer func() {
		if err != nil {
			s.storageError = "诊断记录未写入磁盘：" + err.Error()
		} else {
			s.storageError = ""
		}
	}()
	var data []byte
	for {
		data, err = json.Marshal(diskData{Version: 1, Mode: s.mode, Runs: s.runs})
		if err != nil {
			return err
		}
		if len(data) <= maxBytes {
			break
		}
		if len(s.runs) <= 1 {
			return errors.New("诊断记录超过8MiB")
		}
		s.runs = s.runs[:len(s.runs)-1]
	}
	if err = securefile.Mkdir(filepath.Dir(s.path)); err != nil {
		return err
	}
	if info, statErr := os.Lstat(s.path); statErr == nil {
		if !info.Mode().IsRegular() {
			return errors.New("诊断目标不是普通文件")
		}
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(s.path), ".diagnostics-"+hex.EncodeToString(nonce[:]))
	defer os.Remove(tmp)
	if err = securefile.Write(tmp, data); err != nil {
		return err
	}
	if err = os.Rename(tmp, s.path); err != nil {
		return fmt.Errorf("替换诊断文件失败：%w", err)
	}
	return nil
}

func appendBounded[T any](values []T, value T, limit int) []T {
	if len(values) >= limit {
		copy(values, values[len(values)-limit+1:])
		values = values[:limit-1]
	}
	return append(values, value)
}

func trim(value string, limit int) string {
	value = strings.ToValidUTF8(value, "�")
	if len(value) <= limit {
		return value
	}
	value = value[:limit]
	for !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}

func cloneDetails(details map[string]any) map[string]any {
	if details == nil {
		return nil
	}
	data, err := json.Marshal(details)
	if err != nil || len(data) > 4096 {
		return map[string]any{"omitted": "diagnostic details cannot be encoded or exceed 4096 bytes"}
	}
	var result map[string]any
	if json.Unmarshal(data, &result) != nil {
		return nil
	}
	return result
}
