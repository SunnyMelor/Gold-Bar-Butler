package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The scanner only takes screenshots and writes report files. The launcher is
// the single uploader, exactly as before.  Reports already present when the
// watcher starts for the first time are treated as history and skipped; every
// later report is uploaded once, in filename order.
func (l *Launcher) reportPaths() []string {
	paths, _ := filepath.Glob(filepath.Join(l.oxxnDir, "screenshots", "report_*.json"))
	sort.Strings(paths)
	return paths
}

func (l *Launcher) startUploadWatcher() {
	l.uploadMu.Lock()
	if l.watcherCancel != nil {
		l.uploadMu.Unlock()
		return
	}
	if !l.reportsSeeded {
		for _, p := range l.reportPaths() {
			l.knownReports[p] = struct{}{}
		}
		l.reportsSeeded = true
	}
	ctx, cancel := context.WithCancel(l.ctx)
	l.watcherCancel = cancel
	l.uploadMu.Unlock()

	l.watcherWG.Add(1)
	go func() {
		defer l.watcherWG.Done()
		l.uploadWatchLoop(ctx)
	}()
	l.log("报表上传监听已启动")
}

func (l *Launcher) stopUploadWatcher() {
	l.uploadMu.Lock()
	cancel := l.watcherCancel
	l.watcherCancel = nil
	l.uploadMu.Unlock()
	if cancel != nil {
		cancel()
		l.watcherWG.Wait()
	}
}

func (l *Launcher) uploadWatchLoop(ctx context.Context) {
	// Run one pass immediately so a report that appeared just before the
	// watcher started is picked up without an extra 2 second delay.
	for {
		l.uploadPass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

// uploadPass scans reports in ascending filename order. A network failure
// stops the pass so a newer report for the same role can never overtake an
// older one; failed reports stay pending and are retried on the next pass.
func (l *Launcher) uploadPass(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	l.bridgeScannerLog()
	for _, reportPath := range l.reportPaths() {
		if ctx.Err() != nil {
			return
		}
		l.uploadMu.Lock()
		_, alreadyKnown := l.knownReports[reportPath]
		l.uploadMu.Unlock()
		if alreadyKnown {
			continue
		}
		status := l.handleReportFile(ctx, reportPath)
		switch status {
		case reportUploaded:
			l.uploadMu.Lock()
			l.knownReports[reportPath] = struct{}{}
			l.uploadMu.Unlock()
		case reportDead:
			l.uploadMu.Lock()
			l.knownReports[reportPath] = struct{}{}
			l.uploadMu.Unlock()
		case reportNetworkRetry:
			// Preserve ordering: retry this report before later ones.
			return
		default:
			// Transient parse failure (file may still be being written).
			continue
		}
	}
}

type uploadOutcome int

const (
	reportTransient uploadOutcome = iota
	reportUploaded
	reportDead
	reportNetworkRetry
)

type reportWindow struct {
	Role  any `json:"role"`
	Title any `json:"title"`
}

type scanReport struct {
	Window  reportWindow     `json:"window"`
	Results []map[string]any `json:"results"`
}

func (l *Launcher) handleReportFile(ctx context.Context, reportPath string) uploadOutcome {
	base := filepath.Base(reportPath)
	raw, err := os.ReadFile(reportPath)
	if err != nil {
		l.logf("解析报表失败 %s: %v", base, err)
		return l.transientFailure(reportPath)
	}
	var rep scanReport
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&rep); err != nil {
		l.logf("解析报表失败 %s: %v", base, err)
		return l.transientFailure(reportPath)
	}
	// A complete JSON document might still be followed by garbage while a
	// file is being written; make sure nothing but whitespace remains.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		l.logf("解析报表失败 %s: 文件内容未写完", base)
		return l.transientFailure(reportPath)
	}

	l.uploadMu.Lock()
	delete(l.transientAttempts, reportPath)
	l.uploadMu.Unlock()

	role := "未知角色"
	if s := truthyString(rep.Window.Role); s != "" {
		role = s
	}
	title := ""
	if s := truthyString(rep.Window.Title); s != "" {
		title = s
	}

	var (
		found    bool
		quantity int64
		text     string
	)
	for _, r := range rep.Results {
		if !truthy(r["ok"]) {
			continue
		}
		found = true
		text = stringValue(r["text"])
		q, ok := extractQuantity(text)
		if !ok {
			l.logf("报表 %s: 无法从 '%s' 提取数量", base, text)
			// The file is complete JSON and the OCR result is unusable. Do not
			// retry it forever and flood the log; a new scan creates a new file.
			return reportDead
		}
		quantity = q
		break
	}
	if !found {
		l.logf("报表 %s: 没有识别成功的区域", base)
		return reportDead
	}

	ok, err := l.postRecord(ctx, role, quantity, title)
	if !ok {
		if err != nil {
			l.logf("上报失败 %s: %v", role, err)
		}
		l.beepError()
		return reportNetworkRetry
	}
	l.logf("自动上报成功: %s: %d 金条", role, quantity)
	l.beepSuccess()
	return reportUploaded
}

func (l *Launcher) transientFailure(reportPath string) uploadOutcome {
	l.uploadMu.Lock()
	l.transientAttempts[reportPath]++
	attempts := l.transientAttempts[reportPath]
	l.uploadMu.Unlock()
	if attempts >= 5 {
		l.logf("报表 %s 连续 %d 次无法解析，已跳过（请检查扫描器输出）", filepath.Base(reportPath), attempts)
		return reportDead
	}
	return reportTransient
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		f, err := x.Float64()
		return err == nil && f != 0
	case float64:
		return x != 0
	default:
		return true
	}
}

func truthyString(v any) string {
	if !truthy(v) {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	default:
		return fmt.Sprint(x)
	}
}

func stringValue(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	// Python's (text or '').strip() would raise for non-string truthy values,
	// which the old watcher caught as a parse failure. Treating it as text is
	// more useful and still safe because extractQuantity validates digits.
	return fmt.Sprint(v)
}

var (
	wanPattern    = regexp.MustCompile(`(\d+(?:\.\d+)?)万`)
	digitsPattern = regexp.MustCompile(`\d+`)
)

// extractQuantity is a direct port of modern_launcher.py _extract_quantity.
// It intentionally keeps the old edge-case behaviour, including "约 12.5 万元"
// -> 12, because that is the contract the scanner was built against.
func extractQuantity(text string) (int64, bool) {
	t := strings.TrimSpace(text)
	if t == "" {
		return 0, false
	}
	if strings.Contains(t, "万") {
		if m := wanPattern.FindStringSubmatch(t); len(m) == 2 {
			f, err := strconv.ParseFloat(m[1], 64)
			if err == nil {
				return int64(math.Trunc(f * 10000)), true
			}
		}
	}
	nums := digitsPattern.FindAllString(t, -1)
	if len(nums) == 0 {
		return 0, false
	}
	longest := nums[0]
	for _, n := range nums[1:] {
		if len(n) > len(longest) {
			longest = n
		}
	}
	q, err := strconv.ParseInt(longest, 10, 64)
	if err != nil {
		return 0, false
	}
	return q, true
}

func (l *Launcher) postRecord(ctx context.Context, accountName string, quantity int64, windowTitle string) (bool, error) {
	payload, err := json.Marshal(map[string]any{
		"account_name": accountName,
		"quantity":     quantity,
		"window_title": windowTitle,
	})
	if err != nil {
		return false, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	url := fmt.Sprintf("http://127.0.0.1:%d/api/record", l.port)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := l.httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	// Refuse to treat a random local service on port 8080 as our backend.
	if resp.Header.Get(serverHeaderName) != serverHeaderValue {
		return false, fmt.Errorf("端口 %d 上的服务不是金条管家", l.port)
	}
	return true, nil
}

func (l *Launcher) beepSuccess() {
	if l.disableBeep {
		return
	}
	playBeep(1000, 200)
	time.Sleep(100 * time.Millisecond)
	playBeep(1200, 200)
}

func (l *Launcher) beepError() {
	if l.disableBeep {
		return
	}
	l.uploadMu.Lock()
	now := time.Now()
	if !l.lastErrorBeep.IsZero() && now.Sub(l.lastErrorBeep) < 10*time.Second {
		l.uploadMu.Unlock()
		return
	}
	l.lastErrorBeep = now
	l.uploadMu.Unlock()
	playBeep(250, 300)
	time.Sleep(100 * time.Millisecond)
	playBeep(250, 300)
}

// bridgeScannerLog forwards newly appended scanner log lines into app.log
// with the same "[oxxn]" prefix as the Python launcher. Starting at the file
// size observed when the launcher starts avoids replaying the entire history
// (a bug in the old implementation). Only complete lines are consumed so a
// line cannot be duplicated or split.
func (l *Launcher) bridgeScannerLog() {
	logPath := filepath.Join(l.oxxnDir, "screenshot.log")
	info, err := os.Stat(logPath)
	if err != nil {
		return
	}
	size := info.Size()
	if size < l.logOffset {
		l.logOffset = 0 // rotated/truncated
	}
	if size == l.logOffset {
		return
	}
	f, err := os.Open(logPath)
	if err != nil {
		return
	}
	defer f.Close()
	if _, err := f.Seek(l.logOffset, io.SeekStart); err != nil {
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, size-l.logOffset))
	if err != nil || len(data) == 0 {
		return
	}
	lastNewline := bytes.LastIndexByte(data, '\n')
	if lastNewline < 0 {
		return // wait for a complete line
	}
	complete := data[:lastNewline+1]
	l.logOffset += int64(len(complete))
	for _, line := range strings.Split(string(complete), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			l.logger.Infof("[oxxn] %s", line)
		}
	}
}
