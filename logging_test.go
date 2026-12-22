package main

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readZipNames(t *testing.T, path string) map[string]string {
	t.Helper()
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	out := map[string]string{}
	for _, f := range r.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(rc)
		_ = rc.Close()
		out[f.Name] = string(data)
	}
	return out
}

func TestLoggerWritesUnifiedFormat(t *testing.T) {
	dir := t.TempDir()
	logger := newLogger("launcher", dir, false)
	logger.Info("启动完成")
	logger.Warnf("端口 %d 被占用", 8080)
	raw, err := os.ReadFile(filepath.Join(dir, "logs", "app.log"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, " - [launcher] - INFO - 启动完成\n") {
		t.Fatalf("unexpected log format:\n%s", text)
	}
	if !strings.Contains(text, " - [launcher] - WARNING - 端口 8080 被占用\n") {
		t.Fatalf("warning log missing:\n%s", text)
	}
}

func TestArchiveOldLogsThenExportLogs(t *testing.T) {
	dir := t.TempDir()
	logsDir := filepath.Join(dir, "logs")
	archiveDir := filepath.Join(logsDir, "archive")
	if err := os.MkdirAll(archiveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logsDir, "app.log"), []byte("old app log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logsDir, "app.log.1"), []byte("old rotated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(archiveDir, "2026-12-19.zip"), []byte("existing archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	archivePath, err := archiveOldLogs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if archivePath == "" {
		t.Fatal("expected archive path")
	}
	if _, err := os.Stat(filepath.Join(logsDir, "app.log")); !os.IsNotExist(err) {
		t.Fatal("app.log should be removed after archiving")
	}
	if _, err := os.Stat(filepath.Join(logsDir, "app.log.1")); !os.IsNotExist(err) {
		t.Fatal("app.log.1 should be removed after archiving")
	}
	entries := readZipNames(t, archivePath)
	if entries["app.log"] != "old app log\n" || entries["app.log.1"] != "old rotated\n" {
		t.Fatalf("archive entries = %v", entries)
	}

	// Create a live log again and export both it and all archived zips.
	if err := os.WriteFile(filepath.Join(logsDir, "app.log"), []byte("live log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	exportRel, err := exportLogs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(exportRel, "downloads"+string(os.PathSeparator)+"log_export_") {
		t.Fatalf("unexpected export path %q", exportRel)
	}
	exported := readZipNames(t, filepath.Join(dir, exportRel))
	if exported["app.log"] != "live log\n" {
		t.Fatalf("exported app.log = %q", exported["app.log"])
	}
	if _, ok := exported["archive/2026-12-19.zip"]; !ok {
		t.Fatalf("export missing existing archive: %v", exported)
	}
	archiveBase := filepath.Base(archivePath)
	if _, ok := exported["archive/"+archiveBase]; !ok {
		t.Fatalf("export missing new archive %s: %v", archiveBase, exported)
	}
	// A second archive on the same day must not overwrite the first one.
	if err := os.WriteFile(filepath.Join(logsDir, "app.log"), []byte("second live log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	second, err := archiveOldLogs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if second == archivePath {
		t.Fatal("second archive overwrote same-day archive")
	}
}
