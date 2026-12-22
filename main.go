package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const appVersion = "1.4.0-go"

func executableDir() string {
	exe, err := os.Executable()
	if err == nil {
		if abs, absErr := filepath.Abs(exe); absErr == nil {
			return filepath.Dir(abs)
		}
		return filepath.Dir(exe)
	}
	wd, _ := os.Getwd()
	return wd
}

func envInt(name string, def int) int {
	if raw := strings.TrimSpace(os.Getenv(name)); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil {
			return v
		}
	}
	return def
}

func main() {
	baseDefault := executableDir()
	portDefault := envInt("GOLDBAR_PORT", 8080)

	serverMode := flag.Bool("server", false, "只运行 Web 后端（由启动器自动调用）")
	port := flag.Int("port", portDefault, "Web 服务端口")
	base := flag.String("base", baseDefault, "数据根目录（records.db / logs / downloads）")
	db := flag.String("db", "", "SQLite 数据库路径（默认 <base>/records.db）")
	autostart := flag.Bool("autostart", false, "启动器打开后自动启动服务")
	version := flag.Bool("version", false, "显示版本并退出")
	flag.Parse()

	if *version {
		fmt.Printf("金条管家 %s\n", appVersion)
		return
	}
	baseDir, err := filepath.Abs(*base)
	if err != nil {
		baseDir = *base
	}
	dbPath := *db
	if dbPath == "" {
		dbPath = defaultDBPath(baseDir)
	}
	if *serverMode {
		os.Exit(runServer(baseDir, dbPath, *port))
	}
	os.Exit(runLauncher(baseDir, *port, *autostart))
}
