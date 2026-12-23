package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestExtractQuantityGolden(t *testing.T) {
	cases := []struct {
		text string
		want int64
		ok   bool
	}{
		{"50097", 50097, true},
		{"0", 0, true},
		{"135万", 1350000, true},
		{"1.35万", 13500, true},
		{"12.5万（含税）", 125000, true},
		{"12万3456", 120000, true},
		{"约 12.5 万元", 12, true}, // deliberately preserves the old parser's edge case
		{"1,234", 234, true},
		{"1 000", 0, true},
		{"12.34.5万", 345000, true},
		{"abc", 0, false},
		{"空", 0, false},
		{"万", 0, false},
		{"", 0, false},
		{"   ", 0, false},
	}
	for _, tc := range cases {
		got, ok := extractQuantity(tc.text)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("extractQuantity(%q) = (%d, %v), want (%d, %v)", tc.text, got, ok, tc.want, tc.ok)
		}
	}
}

func writeReportFileWithConfidence(t *testing.T, path, role, title, text string, confidence any, ok bool) {
	t.Helper()
	result := map[string]any{"region": "金条", "text": text, "ok": ok}
	if confidence != nil {
		result["confidence"] = confidence
	}
	rep := map[string]any{
		"scan_id": path,
		"window":  map[string]any{"role": role, "title": title, "server": "测试服", "game": "明日之后"},
		"results": []any{result},
	}
	data, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestUploaderRepairsLowResOCRLetterB replays the real 47x15 low-resolution
// misread: the scanner wrote text "14237B" (truth 142378), confidence 0.953.
// The uploader must post 142378 (never the truncated 14237) and must keep the
// original text/confidence in the log while leaving the API payload unchanged.
func TestUploaderRepairsLowResOCRLetterB(t *testing.T) {
	sink, port := startUploadSink(t)
	l, _ := newUploadTestLauncher(t, port)
	report := filepath.Join(l.oxxnDir, "screenshots", "report_20261222_225019_278.json")
	writeReportFileWithConfidence(t, report, "戬梦12", "戬梦12 -  - 学神附体 - 明日之后", "14237B", 0.95334, true)

	if got := l.handleReportFile(context.Background(), report); got != reportUploaded {
		t.Fatalf("handleReportFile = %v, want reportUploaded", got)
	}
	uploads := sink.snapshot()
	if len(uploads) != 1 {
		t.Fatalf("uploaded %d records, want 1", len(uploads))
	}
	body := uploads[0].body
	if fmt.Sprint(body["quantity"]) != "142378" {
		t.Fatalf("quantity = %v, want 142378 (must not silently truncate 14237B to 14237)", body["quantity"])
	}
	if body["account_name"] != "戬梦12" || body["window_title"] != "戬梦12 -  - 学神附体 - 明日之后" {
		t.Fatalf("unexpected payload: %+v", body)
	}
	// API contract unchanged: only account_name, quantity, window_title.
	if len(body) != 3 {
		t.Fatalf("payload keys = %v, want exactly account_name/quantity/window_title", body)
	}

	appLog, err := os.ReadFile(filepath.Join(l.baseDir, "logs", "app.log"))
	if err != nil {
		t.Fatal(err)
	}
	logText := string(appLog)
	for _, want := range []string{"14237B", "0.953", "OCR 数字清洗", "142378"} {
		if !strings.Contains(logText, want) {
			t.Errorf("app.log does not contain %q; raw OCR value/confidence must be preserved:\n%s", want, logText)
		}
	}
}

// TestUploaderRejectsUnrepairableOCRMix ensures an ambiguous mixed token is
// ignored instead of being silently truncated to its digits ("14237X" must
// never become 14237).
func TestUploaderRejectsUnrepairableOCRMix(t *testing.T) {
	sink, port := startUploadSink(t)
	l, _ := newUploadTestLauncher(t, port)
	report := filepath.Join(l.oxxnDir, "screenshots", "report_20261223_010000_000.json")
	writeReportFileWithConfidence(t, report, "角色A", "", "14237X", 0.95, true)

	if got := l.handleReportFile(context.Background(), report); got != reportDead {
		t.Fatalf("handleReportFile = %v, want reportDead", got)
	}
	if n := len(sink.snapshot()); n != 0 {
		t.Fatalf("uploaded %d records for an unrepairable OCR token, want 0", n)
	}
	appLog, err := os.ReadFile(filepath.Join(l.baseDir, "logs", "app.log"))
	if err != nil {
		t.Fatal(err)
	}
	logText := string(appLog)
	for _, want := range []string{"14237X", "0.95", "无法从 OCR 文本"} {
		if !strings.Contains(logText, want) {
			t.Errorf("app.log does not contain %q:\n%s", want, logText)
		}
	}
}

// TestUploaderKeepsPureDigitsAndLegacyUnits guards against the OCR clean-up
// changing ordinary scans.
func TestUploaderKeepsPureDigitsAndLegacyUnits(t *testing.T) {
	cases := []struct {
		text string
		want string
	}{
		{"139391", "139391"},
		{"135万", "1350000"},
	}
	for _, tc := range cases {
		sink, port := startUploadSink(t)
		l, _ := newUploadTestLauncher(t, port)
		report := filepath.Join(l.oxxnDir, "screenshots", "report_20261223_010001_000.json")
		writeReportFileWithConfidence(t, report, "角色B", "", tc.text, 0.999, true)
		if got := l.handleReportFile(context.Background(), report); got != reportUploaded {
			t.Fatalf("handleReportFile(%q) = %v, want reportUploaded", tc.text, got)
		}
		uploads := sink.snapshot()
		if len(uploads) != 1 || fmt.Sprint(uploads[0].body["quantity"]) != tc.want {
			t.Fatalf("text %q uploaded %+v, want quantity %s", tc.text, uploads, tc.want)
		}
	}
}

type uploadAttempt struct {
	path string
	body map[string]any
}

type uploadSink struct {
	mu       sync.Mutex
	attempts []uploadAttempt
	tried    []string
	fail     atomic.Bool
}

func (s *uploadSink) handler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(serverHeaderName, serverHeaderValue)
	if r.URL.Path != "/api/record" {
		http.NotFound(w, r)
		return
	}
	var body map[string]any
	dec := json.NewDecoder(r.Body)
	dec.UseNumber()
	_ = dec.Decode(&body)
	s.mu.Lock()
	s.tried = append(s.tried, fmt.Sprintf("%v", body["quantity"]))
	s.mu.Unlock()
	if s.fail.Load() {
		http.Error(w, "simulated outage", http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	s.attempts = append(s.attempts, uploadAttempt{path: r.URL.Path, body: body})
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"success":true,"message":"数据已记录","changed":true}`)
}

func (s *uploadSink) snapshot() []uploadAttempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]uploadAttempt(nil), s.attempts...)
}

func (s *uploadSink) triedSnapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.tried...)
}

func startUploadSink(t *testing.T) (*uploadSink, int) {
	t.Helper()
	sink := &uploadSink{}
	srv := httptest.NewServer(http.HandlerFunc(sink.handler))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return sink, port
}

func newUploadTestLauncher(t *testing.T, port int) (*Launcher, string) {
	t.Helper()
	dir := t.TempDir()
	onnxDir := filepath.Join(dir, "onnx")
	if err := os.MkdirAll(filepath.Join(onnxDir, "screenshots"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Launcher{
		baseDir:           dir,
		oxxnDir:           onnxDir,
		port:              port,
		logger:            newLogger("test", dir, false),
		ctx:               context.Background(),
		knownReports:      map[string]struct{}{},
		transientAttempts: map[string]int{},
		httpClient:        &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}},
		disableBeep:       true,
	}, dir
}

func writeReportFile(t *testing.T, path, role, title, text string, ok bool) {
	t.Helper()
	rep := map[string]any{
		"scan_id": path,
		"window":  map[string]any{"role": role, "title": title, "server": "测试服", "game": "明日之后"},
		"results": []any{map[string]any{"region": "金条", "text": text, "ok": ok}},
	}
	data, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestUploaderSeedsHistoryAndUploadsNewReport(t *testing.T) {
	sink, port := startUploadSink(t)
	l, dir := newUploadTestLauncher(t, port)
	shots := filepath.Join(l.oxxnDir, "screenshots")
	oldReport := filepath.Join(shots, "report_20261220_100000_000.json")
	writeReportFile(t, oldReport, "历史角色", "历史角色 - S - 明日之后", "111", true)

	l.startUploadWatcher()
	newReport := filepath.Join(shots, "report_20261220_100001_000.json")
	writeReportFile(t, newReport, "新角色10", "新角色10 -  - 学神附体 - 明日之后", "135万", true)

	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) && len(sink.snapshot()) < 1 {
		time.Sleep(50 * time.Millisecond)
	}
	l.stopUploadWatcher()
	got := sink.snapshot()
	if len(got) != 1 {
		t.Fatalf("uploaded %d records, want 1: %+v", len(got), got)
	}
	body := got[0].body
	if body["account_name"] != "新角色10" || body["window_title"] != "新角色10 -  - 学神附体 - 明日之后" {
		t.Fatalf("unexpected payload: %+v", body)
	}
	if fmt.Sprint(body["quantity"]) != "1350000" {
		t.Fatalf("quantity = %v, want 1350000", body["quantity"])
	}
	// A second pass must not re-upload either the new or the historical report.
	l.uploadPass(context.Background())
	if n := len(sink.snapshot()); n != 1 {
		t.Fatalf("after repeat pass uploads = %d, want 1", n)
	}
	// The reports live under <base>/onnx/screenshots.
	if _, err := os.Stat(filepath.Join(dir, "onnx", "screenshots")); err != nil {
		t.Fatal(err)
	}
}

func TestUploaderPreservesOrderAfterNetworkFailure(t *testing.T) {
	sink, port := startUploadSink(t)
	l, _ := newUploadTestLauncher(t, port)
	shots := filepath.Join(l.oxxnDir, "screenshots")
	// Seed the existing-history set as if the watcher had just started.
	writeReportFile(t, filepath.Join(shots, "report_20261220_090000_000.json"), "旧角色", "", "1", true)
	for p := range map[string]struct{}{filepath.Join(shots, "report_20261220_090000_000.json"): {}} {
		l.knownReports[p] = struct{}{}
	}
	a := filepath.Join(shots, "report_20261220_100000_001.json")
	b := filepath.Join(shots, "report_20261220_100000_002.json")
	writeReportFile(t, a, "同账号", "", "100", true)
	writeReportFile(t, b, "同账号", "", "200", true)

	sink.fail.Store(true)
	l.uploadPass(context.Background())
	if got := sink.triedSnapshot(); len(got) != 1 || got[0] != "100" {
		t.Fatalf("during outage tried %v, want only the oldest report [100]", got)
	}
	// The first report is still pending; the second must not have overtaken it.
	l.uploadMu.Lock()
	_, knownA := l.knownReports[a]
	_, knownB := l.knownReports[b]
	l.uploadMu.Unlock()
	if knownA || knownB {
		t.Fatalf("failed/pending reports must stay pending: knownA=%v knownB=%v", knownA, knownB)
	}

	sink.fail.Store(false)
	l.uploadPass(context.Background())
	got := sink.snapshot()
	if len(got) != 2 {
		t.Fatalf("uploads after recovery = %d, want 2", len(got))
	}
	if tried := sink.triedSnapshot(); len(tried) != 3 || tried[0] != "100" || tried[1] != "100" || tried[2] != "200" {
		t.Fatalf("attempt order = %v, want [100 100 200]", tried)
	}
	if fmt.Sprint(got[0].body["quantity"]) != "100" || fmt.Sprint(got[1].body["quantity"]) != "200" {
		t.Fatalf("upload order = [%v, %v], want [100, 200]", got[0].body["quantity"], got[1].body["quantity"])
	}
	l.uploadPass(context.Background())
	if n := len(sink.snapshot()); n != 2 {
		t.Fatalf("successful reports were uploaded again: %d", n)
	}
}

func TestUploaderSkipsSemanticFailures(t *testing.T) {
	sink, port := startUploadSink(t)
	l, _ := newUploadTestLauncher(t, port)
	shots := filepath.Join(l.oxxnDir, "screenshots")
	bad := filepath.Join(shots, "report_20261220_100000_000.json")
	writeReportFile(t, bad, "无结果角色", "", "123", false)
	l.uploadPass(context.Background())
	if n := len(sink.snapshot()); n != 0 {
		t.Fatalf("uploads for ok:false report = %d", n)
	}
	l.uploadMu.Lock()
	_, known := l.knownReports[bad]
	l.uploadMu.Unlock()
	if !known {
		t.Fatal("semantically invalid report should be marked dead and not retried forever")
	}
	// A later valid report still uploads.
	good := filepath.Join(shots, "report_20261220_100001_000.json")
	writeReportFile(t, good, "正常角色", "", "456", true)
	l.uploadPass(context.Background())
	got := sink.snapshot()
	if len(got) != 1 || got[0].body["account_name"] != "正常角色" {
		t.Fatalf("valid report after dead-letter = %+v", got)
	}
}

func TestBridgeScannerLogOnlyNewCompleteLines(t *testing.T) {
	l, _ := newUploadTestLauncher(t, 0)
	logPath := filepath.Join(l.oxxnDir, "screenshot.log")
	oldContent := "[old] 上一次运行的历史日志\n"
	if err := os.WriteFile(logPath, []byte(oldContent), 0o644); err != nil {
		t.Fatal(err)
	}
	l.logOffset = int64(len(oldContent))
	appendText := func(s string) {
		f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString(s)
		_ = f.Close()
	}
	appendText("[new] 第一行\n[partial")
	l.bridgeScannerLog()
	appLogNow, _ := os.ReadFile(filepath.Join(l.baseDir, "logs", "app.log"))
	if strings.Contains(string(appLogNow), "历史日志") {
		t.Fatal("bridge replayed historical screenshot.log content")
	}
	if !strings.Contains(string(appLogNow), "[oxxn] [new] 第一行") {
		t.Fatalf("bridge did not forward new complete line:\n%s", appLogNow)
	}
	if strings.Contains(string(appLogNow), "partial") {
		t.Fatal("bridge forwarded an incomplete line")
	}
	appendText(" 续行\n")
	l.bridgeScannerLog()
	appLogAfter, _ := os.ReadFile(filepath.Join(l.baseDir, "logs", "app.log"))
	if !strings.Contains(string(appLogAfter), "[oxxn] [partial 续行") {
		t.Fatalf("bridge did not forward continued line once:\n%s", appLogAfter)
	}
	if strings.Count(string(appLogAfter), "第一行") != 1 {
		t.Fatal("bridge duplicated an already-forwarded line")
	}
}
