package main

import (
	"fmt"
	"net"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	shell32DLL    = windows.NewLazySystemDLL("shell32.dll")
	shellExecuteW = shell32DLL.NewProc("ShellExecuteW")
	kernel32DLL   = windows.NewLazySystemDLL("kernel32.dll")
	beepProc      = kernel32DLL.NewProc("Beep")
)

// shellExecute wraps ShellExecuteW. A return value > 32 means success; the
// values 0..32 are legacy error codes (e.g. 5 = access denied / UAC cancelled).
func shellExecute(verb, file, params, directory string, show int) int {
	verbPtr, err := windows.UTF16PtrFromString(verb)
	if err != nil {
		return 0
	}
	filePtr, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return 0
	}
	var paramsPtr, dirPtr *uint16
	if params != "" {
		paramsPtr, _ = windows.UTF16PtrFromString(params)
	}
	if directory != "" {
		dirPtr, _ = windows.UTF16PtrFromString(directory)
	}
	r1, _, _ := shellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(filePtr)),
		uintptr(unsafe.Pointer(paramsPtr)),
		uintptr(unsafe.Pointer(dirPtr)),
		uintptr(show),
	)
	return int(r1)
}

func openURL(url string) bool {
	return shellExecute("open", url, "", "", 1) > 32
}

func playBeep(freq, durationMS uintptr) {
	_, _, _ = beepProc.Call(freq, durationMS)
}

func checkPort(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func processIDsByName(exeName string) []uint32 {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil || snapshot == windows.InvalidHandle {
		return nil
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	ids := make([]uint32, 0)
	if err := windows.Process32First(snapshot, &entry); err != nil {
		return nil
	}
	for {
		name := windows.UTF16ToString(entry.ExeFile[:])
		if strings.EqualFold(name, exeName) {
			ids = append(ids, entry.ProcessID)
		}
		if err := windows.Process32Next(snapshot, &entry); err != nil {
			break
		}
	}
	return ids
}

func isProcessRunning(exeName string) bool {
	return len(processIDsByName(exeName)) > 0
}

// terminateProcesses tries to terminate every matching process directly.
// Returns how many processes still appear to be alive afterwards. If any
// remain, the caller may request an elevated taskkill through UAC because the
// scanner runs with administrator rights.
func terminateProcesses(exeName string) (remaining int, denied bool) {
	ids := processIDsByName(exeName)
	if len(ids) == 0 {
		return 0, false
	}
	for _, pid := range ids {
		h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
		if err != nil {
			denied = true
			continue
		}
		if err := windows.TerminateProcess(h, 1); err != nil {
			denied = true
		}
		_ = windows.CloseHandle(h)
	}
	// Give Windows a moment to reap the processes.
	for i := 0; i < 10; i++ {
		remaining = len(processIDsByName(exeName))
		if remaining == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return remaining, denied
}

func terminateWithTaskkill(exeName string) bool {
	// ShellExecute returns only the UAC/launch result, so poll for exit.
	res := shellExecute("runas", "taskkill.exe", "/F /IM "+exeName, "", 0)
	if res <= 32 {
		return false
	}
	for i := 0; i < 30; i++ {
		if !isProcessRunning(exeName) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return !isProcessRunning(exeName)
}
