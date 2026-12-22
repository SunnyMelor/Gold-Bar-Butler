package main

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Logger writes the same line format and file location as log.py:
//
//	YYYY-MM-DD HH:MM:SS - [component] - LEVEL - message
//
// Both the launcher and the web-server process append to logs/app.log.
type Logger struct {
	mu        sync.Mutex
	component string
	filePath  string
	toStdout  bool
}

func newLogger(component, baseDir string, toStdout bool) *Logger {
	return &Logger{
		component: component,
		filePath:  filepath.Join(baseDir, "logs", "app.log"),
		toStdout:  toStdout,
	}
}

func (l *Logger) write(level, message string) {
	line := fmt.Sprintf("%s - [%s] - %s - %s\n", nowBeijing().Format(timeLayout), l.component, level, message)
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(l.filePath), 0o755); err == nil {
		if f, err := os.OpenFile(l.filePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			_, _ = f.WriteString(line)
			_ = f.Close()
		}
	}
	if l.toStdout {
		_, _ = io.WriteString(os.Stdout, line)
	}
}

func (l *Logger) Info(message string)               { l.write("INFO", message) }
func (l *Logger) Infof(format string, args ...any)  { l.write("INFO", fmt.Sprintf(format, args...)) }
func (l *Logger) Warn(message string)               { l.write("WARNING", message) }
func (l *Logger) Warnf(format string, args ...any)  { l.write("WARNING", fmt.Sprintf(format, args...)) }
func (l *Logger) Errorf(format string, args ...any) { l.write("ERROR", fmt.Sprintf(format, args...)) }
func (l *Logger) Debugf(format string, args ...any) { l.write("DEBUG", fmt.Sprintf(format, args...)) }

// archiveOldLogs reproduces log.py archive_old_logs(): zip the loose *.log
// files in logs/ into logs/archive/<date>.zip and remove the originals.
func archiveOldLogs(baseDir string) (string, error) {
	logsDir := filepath.Join(baseDir, "logs")
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	var logFiles []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, ".log") || strings.Contains(name, ".log.") {
			logFiles = append(logFiles, filepath.Join(logsDir, name))
		}
	}
	if len(logFiles) == 0 {
		return "", nil
	}
	sort.Strings(logFiles)
	archiveDir := filepath.Join(logsDir, "archive")
	if err := os.MkdirAll(archiveDir, 0o755); err != nil {
		return "", err
	}
	now := nowBeijing()
	zipName := now.Format("2006-01-02") + ".zip"
	zipPath := filepath.Join(archiveDir, zipName)
	if _, err := os.Stat(zipPath); err == nil {
		zipName = now.Format("2006-01-02_150405") + ".zip"
		zipPath = filepath.Join(archiveDir, zipName)
	}
	if err := writeZip(zipPath, func(zw *zip.Writer) error {
		for _, fp := range logFiles {
			if err := addFileToZip(zw, fp, filepath.Base(fp)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return "", err
	}
	for _, fp := range logFiles {
		_ = os.Remove(fp)
	}
	return zipPath, nil
}

// exportLogs builds the zip used by the launcher's 导出日志 button.  app.log
// goes in the root and archived zips go under archive/, matching the old
// launcher.
func exportLogs(baseDir string) (string, error) {
	downloadsDir := filepath.Join(baseDir, "downloads")
	if err := os.MkdirAll(downloadsDir, 0o755); err != nil {
		return "", err
	}
	name := "log_export_" + nowBeijing().Format("20060102_150405") + ".zip"
	relative := filepath.Join("downloads", name)
	zipPath := filepath.Join(downloadsDir, name)
	appLog := filepath.Join(baseDir, "logs", "app.log")
	archiveDir := filepath.Join(baseDir, "logs", "archive")
	err := writeZip(zipPath, func(zw *zip.Writer) error {
		if _, statErr := os.Stat(appLog); statErr == nil {
			if err := addFileToZip(zw, appLog, "app.log"); err != nil {
				return err
			}
		}
		if entries, readErr := os.ReadDir(archiveDir); readErr == nil {
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(e.Name(), ".zip") {
					continue
				}
				if err := addFileToZip(zw, filepath.Join(archiveDir, e.Name()), filepath.Join("archive", e.Name())); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return relative, nil
}

func writeZip(path string, fill func(*zip.Writer) error) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	if err := fill(zw); err != nil {
		_ = zw.Close()
		_ = f.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func addFileToZip(zw *zip.Writer, srcPath, name string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	header, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	header.Name = filepath.ToSlash(name)
	header.Method = zip.Deflate
	dst, err := zw.CreateHeader(header)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return err
}
