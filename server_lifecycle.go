package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	tcpTableOwnerPIDListener = 3
	afInet                   = 2
	afInet6                  = 23
)

var (
	iphlpapiDLL         = windows.NewLazySystemDLL("iphlpapi.dll")
	getExtendedTcpTable = iphlpapiDLL.NewProc("GetExtendedTcpTable")
)

// listenerPIDsOnPort returns the PIDs that own listening TCP sockets on port.
// It asks Windows directly instead of parsing localised netstat output. The
// backend listens on the IPv6 wildcard socket (dual-stack), so both families
// have to be queried.
func listenerPIDsOnPort(port int) ([]uint32, error) {
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("invalid port %d", port)
	}
	var (
		ids  []uint32
		errs []error
		seen = make(map[uint32]struct{})
	)
	for _, family := range []uint32{afInet, afInet6} {
		familyIDs, err := tcpTableListenerPIDs(family, uint16(port))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, pid := range familyIDs {
			if _, ok := seen[pid]; ok {
				continue
			}
			seen[pid] = struct{}{}
			ids = append(ids, pid)
		}
	}
	if len(ids) == 0 && len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return ids, nil
}

func tcpTableListenerPIDs(family uint32, port uint16) ([]uint32, error) {
	var size uint32
	status, _, callErr := getExtendedTcpTable.Call(
		0,
		uintptr(unsafe.Pointer(&size)),
		0,
		uintptr(family),
		tcpTableOwnerPIDListener,
		0,
	)
	if status != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) && status != 0 {
		return nil, tcpTableError("size query", status, callErr)
	}
	if size < 4 {
		return nil, nil
	}
	buf := make([]byte, size)
	status, _, callErr = getExtendedTcpTable.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
		0,
		uintptr(family),
		tcpTableOwnerPIDListener,
		0,
	)
	if status != 0 {
		return nil, tcpTableError("query", status, callErr)
	}

	count := *(*uint32)(unsafe.Pointer(&buf[0]))
	rowSize, portOffset, pidOffset := 24, 8, 20
	if family == afInet6 {
		// MIB_TCP6ROW_OWNER_PID is 56 bytes on both x86 and x64 (all fields
		// are 32-bit values or byte arrays).
		rowSize, portOffset, pidOffset = 56, 20, 52
	}
	if int(count) > (len(buf)-4)/rowSize {
		count = uint32((len(buf) - 4) / rowSize)
	}
	ids := make([]uint32, 0, 1)
	for i := uint32(0); i < count; i++ {
		row := buf[4+int(i)*rowSize:]
		rawPort := *(*uint32)(unsafe.Pointer(&row[portOffset]))
		// dwLocalPort is stored in network byte order in the low 16 bits.
		localPort := uint16(rawPort)<<8 | uint16(rawPort)>>8
		if localPort != port {
			continue
		}
		if pid := *(*uint32)(unsafe.Pointer(&row[pidOffset])); pid != 0 {
			ids = append(ids, pid)
		}
	}
	return ids, nil
}

func tcpTableError(stage string, status uintptr, callErr error) error {
	if callErr != nil && !errors.Is(callErr, windows.ERROR_SUCCESS) {
		return fmt.Errorf("GetExtendedTcpTable %s失败: %w", stage, callErr)
	}
	return fmt.Errorf("GetExtendedTcpTable %s失败: status=%d", stage, status)
}

// serverRecord is a small crash-recovery hint. It is deliberately not the
// source of truth: before trusting a PID, the lifecycle code verifies that it
// still owns the configured listening port and runs the same executable.
type serverRecord struct {
	PID       uint32 `json:"pid"`
	Port      int    `json:"port"`
	ExePath   string `json:"exe_path"`
	BaseDir   string `json:"base_dir"`
	StartedAt string `json:"started_at,omitempty"`
}

func serverRecordPath(baseDir string, port int) string {
	return filepath.Join(baseDir, "logs", fmt.Sprintf("server-%d.json", port))
}

func readServerRecord(baseDir string, port int) (serverRecord, error) {
	var rec serverRecord
	data, err := os.ReadFile(serverRecordPath(baseDir, port))
	if err != nil {
		return rec, err
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return serverRecord{}, err
	}
	return rec, nil
}

func writeServerRecord(rec serverRecord) error {
	dir := filepath.Dir(serverRecordPath(rec.BaseDir, rec.Port))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "server-record-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// os.Rename replaces the destination atomically on Windows (MoveFileEx
	// with MOVEFILE_REPLACE_EXISTING).
	if err := os.Rename(tmpPath, serverRecordPath(rec.BaseDir, rec.Port)); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// removeServerRecord removes the record only when it still describes pid.
// That prevents a closing launcher from deleting a newer launcher's record.
func removeServerRecord(baseDir string, port int, pid uint32) {
	rec, err := readServerRecord(baseDir, port)
	if err != nil {
		return
	}
	if pid == 0 || rec.PID == pid {
		_ = os.Remove(serverRecordPath(baseDir, port))
	}
}

func sameExecutablePath(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if abs, err := filepath.Abs(a); err == nil {
		a = abs
	}
	if abs, err := filepath.Abs(b); err == nil {
		b = abs
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// findOwnedServerPID returns the listener PID on port only if it is this
// launcher's backend. A matching image path is required unless the PID also
// matches a record written by a previous launcher run.
func findOwnedServerPID(port int, exePath string, rec serverRecord) (uint32, error) {
	pids, err := listenerPIDsOnPort(port)
	if err != nil {
		return 0, err
	}
	self := uint32(os.Getpid())
	for _, pid := range pids {
		if pid == 0 || pid == self {
			continue
		}
		image, pathErr := queryProcessImagePath(pid)
		if pathErr != nil {
			continue
		}
		if sameExecutablePath(image, exePath) {
			return pid, nil
		}
		if rec.PID == pid && rec.Port == port && sameExecutablePath(image, rec.ExePath) {
			return pid, nil
		}
	}
	return 0, nil
}

func newKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

func terminateProcessByPID(pid uint32) error {
	if pid == 0 {
		return nil
	}
	h, err := windows.OpenProcess(
		windows.PROCESS_TERMINATE|windows.SYNCHRONIZE,
		false,
		pid,
	)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	if err := windows.TerminateProcess(h, 1); err != nil {
		return err
	}
	_, _ = windows.WaitForSingleObject(h, 2000)
	return nil
}

func waitForPortReleased(port int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if !checkPort(port) {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(60 * time.Millisecond)
	}
}
