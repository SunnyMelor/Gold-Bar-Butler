package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeImageName(t *testing.T) {
	cases := map[string]string{
		"my_rust_project.exe":                   "my_rust_project.exe",
		"  my_rust_project.exe  ":               "my_rust_project.exe",
		`"my_rust_project.exe"`:                 "my_rust_project.exe",
		`C:\tools\onnx\my_rust_project.exe`:     "my_rust_project.exe",
		`  "C:\Program Files\x\some app.exe"  `: "some app.exe",
		"":                                      "",
		"   ":                                   "",
		`C:\dir with space\`:                    "",
	}
	for in, want := range cases {
		if got := normalizeImageName(in); got != want {
			t.Errorf("normalizeImageName(%q) = %q, want %q", in, got, want)
		}
	}
}

// gbkInfoLine is the exact stdout bytes a Chinese Windows tasklist prints when
// no task matches; PowerShell/Go read it as GBK, not UTF-8. The parser must
// ignore it rather than crash or mistake it for a row.
const gbkInfoLine = "\xd0\xc5\xcf\xa2\x3a\x20\xc3\xbb\xd3\xd0\xd4\xcb\xd0\xd0\xb5\xc4\xc8\xce\xce\xf1\xc6\xa5\xc5\xe4\xd6\xb8\xb6\xa8\xb1\xea\xd7\xbc\xa1\xa3\r\n"

func TestParseTasklistCSV(t *testing.T) {
	cases := []struct {
		name   string
		output string
		exe    string
		want   []uint32
	}{
		{
			name:   "single elevated scanner row",
			output: "\"my_rust_project.exe\",\"42904\",\"Console\",\"1\",\"4,888 K\"\r\n",
			exe:    "my_rust_project.exe",
			want:   []uint32{42904},
		},
		{
			name:   "multiple instances",
			output: "\"my_rust_project.exe\",\"101\",\"Console\",\"1\",\"1 K\"\r\n\"my_rust_project.exe\",\"202\",\"Console\",\"1\",\"2 K\"\r\n",
			exe:    "my_rust_project.exe",
			want:   []uint32{101, 202},
		},
		{
			name:   "case and whitespace insensitive",
			output: "  \"  MY_RUST_PROJECT.EXE  \",\" 42904 \",\"Console\",\"1\",\"4,888 K\"\r\n",
			exe:    "  My_Rust_Project.exe  ",
			want:   []uint32{42904},
		},
		{
			name:   "path in requested name is reduced to image name",
			output: "\"my_rust_project.exe\",\"42904\",\"Console\",\"1\",\"2 K\"\r\n",
			exe:    `C:\Users\Melor\Desktop\1\onnx\my_rust_project.exe`,
			want:   []uint32{42904},
		},
		{
			name:   "localized GBK info line",
			output: gbkInfoLine,
			exe:    "my_rust_project.exe",
			want:   nil,
		},
		{
			name:   "english info line",
			output: "INFO: No tasks are running which match the specified criteria.\r\n",
			exe:    "my_rust_project.exe",
			want:   nil,
		},
		{
			name:   "english error line",
			output: "ERROR: Invalid argument/option - 'eq'.\r\nType \"TASKLIST /?\" for usage.\r\n",
			exe:    "my_rust_project.exe",
			want:   nil,
		},
		{
			name:   "empty output",
			output: "",
			exe:    "my_rust_project.exe",
			want:   nil,
		},
		{
			name:   "blank lines only",
			output: " \r\n\r\n\t\r\n",
			exe:    "my_rust_project.exe",
			want:   nil,
		},
		{
			name:   "empty exe name",
			output: "\"my_rust_project.exe\",\"42904\",\"Console\",\"1\",\"2 K\"\r\n",
			exe:    "   ",
			want:   nil,
		},
		{
			name:   "other image names are ignored",
			output: "\"other_scanner.exe\",\"111\",\"Console\",\"1\",\"1 K\"\r\n\"my_rust_project.exe\",\"222\",\"Console\",\"1\",\"2 K\"\r\n\"my_rust_project.exe.bak\",\"333\",\"Console\",\"1\",\"3 K\"\r\n",
			exe:    "my_rust_project.exe",
			want:   []uint32{222},
		},
		{
			name:   "header row is ignored",
			output: "\"Image Name\",\"PID\",\"Session Name\",\"Session#\",\"Mem Usage\"\r\n\"my_rust_project.exe\",\"42904\",\"Console\",\"1\",\"4,888 K\"\r\n",
			exe:    "my_rust_project.exe",
			want:   []uint32{42904},
		},
		{
			name:   "invalid or zero pids are ignored",
			output: "\"my_rust_project.exe\",\"not-a-pid\",\"Console\",\"1\",\"1 K\"\r\n\"my_rust_project.exe\",\"0\",\"Console\",\"1\",\"1 K\"\r\n\"my_rust_project.exe\",\"-5\",\"Console\",\"1\",\"1 K\"\r\n\"my_rust_project.exe\",\"\",\"Console\",\"1\",\"1 K\"\r\n\"my_rust_project.exe\",\"42904\",\"Console\",\"1\",\"1 K\"\r\n",
			exe:    "my_rust_project.exe",
			want:   []uint32{42904},
		},
		{
			name:   "duplicate pids are collapsed",
			output: "\"my_rust_project.exe\",\"42904\",\"Console\",\"1\",\"1 K\"\r\n\"MY_RUST_PROJECT.EXE\",\"42904\",\"Console\",\"1\",\"2 K\"\r\n",
			exe:    "my_rust_project.exe",
			want:   []uint32{42904},
		},
		{
			name:   "short rows and trailing text do not panic",
			output: "\"my_rust_project.exe\"\r\n\"my_rust_project.exe\",\r\ntrailing garbage \"unterminated\r\n",
			exe:    "my_rust_project.exe",
			want:   nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseTasklistCSV(tc.output, tc.exe)
			if len(got) != len(tc.want) {
				t.Fatalf("parseTasklistCSV() = %v, want %v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("parseTasklistCSV() = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

// withFakeTasklist swaps the tasklist runner for the duration of a test and
// clears the probe cache before and after.
func withFakeTasklist(t *testing.T, fn func(exeName string) (string, error)) {
	t.Helper()
	old := runTasklist
	runTasklist = fn
	invalidateProcessCache()
	t.Cleanup(func() {
		runTasklist = old
		invalidateProcessCache()
	})
}

// withFakeWindowProbe swaps the window->PID and PID->image-path lookups for the
// duration of a test. It models the Low-integrity view: EnumWindows can see the
// elevated scanner's hidden windows and its image path is readable even though
// Toolhelp/tasklist cannot enumerate the process.
func withFakeWindowProbe(t *testing.T, pids []uint32, paths map[uint32]string) {
	t.Helper()
	oldEnumerate := enumerateWindowPIDs
	oldLookup := lookupProcessImagePath
	enumerateWindowPIDs = func() ([]uint32, error) {
		return append([]uint32(nil), pids...), nil
	}
	lookupProcessImagePath = func(pid uint32) (string, error) {
		path, ok := paths[pid]
		if !ok {
			return "", errors.New("simulated access denied")
		}
		return path, nil
	}
	invalidateProcessCache()
	t.Cleanup(func() {
		enumerateWindowPIDs = oldEnumerate
		lookupProcessImagePath = oldLookup
		invalidateProcessCache()
	})
}

func TestQueryProcessIDsFindsElevatedProcessViaHiddenWindow(t *testing.T) {
	const exe = "goldbar_fake_admin_scanner.exe"
	withFakeWindowProbe(t, []uint32{11, 22, 33, 44, 55}, map[uint32]string{
		11: `C:\Windows\System32\notepad.exe`,
		22: `C:\Users\Melor\Desktop\1\onnx\GOLDBAR_FAKE_ADMIN_SCANNER.EXE`,
		33: `C:\Users\Melor\Desktop\1\onnx\goldbar_fake_admin_scanner.exe.bak`,
		44: `C:\Users\Melor\Desktop\1\onnx\goldbar_fake_admin_scanner.exe`,
		// 55 fails queryProcessImagePath (e.g. a protected process) and is skipped.
	})
	withFakeTasklist(t, func(string) (string, error) {
		t.Error("tasklist was invoked even though the window probe already found the process")
		return "", errors.New("must not be called")
	})
	ids, err := queryProcessIDs(exe)
	if err != nil {
		t.Fatalf("queryProcessIDs: %v", err)
	}
	if len(ids) != 2 || ids[0] != 22 || ids[1] != 44 {
		t.Fatalf("queryProcessIDs via window probe = %v, want [22 44]", ids)
	}
	if !isProcessRunning(exe) {
		t.Fatal("isProcessRunning should report the window-detected process as running")
	}
}

func TestQueryProcessIDsWindowProbeFailureIsNotStopped(t *testing.T) {
	const exe = "goldbar_fake_admin_scanner.exe"
	oldEnumerate := enumerateWindowPIDs
	oldLookup := lookupProcessImagePath
	enumerateWindowPIDs = func() ([]uint32, error) {
		return nil, errors.New("simulated EnumWindows failure")
	}
	lookupProcessImagePath = oldLookup
	invalidateProcessCache()
	t.Cleanup(func() {
		enumerateWindowPIDs = oldEnumerate
		lookupProcessImagePath = oldLookup
		invalidateProcessCache()
	})
	// tasklist succeeds but, from Low integrity, cannot see the elevated
	// scanner and prints the localised INFO line. Combined with a failed
	// window probe, that is "unknown", never "confirmed stopped".
	withFakeTasklist(t, func(string) (string, error) {
		return gbkInfoLine, nil
	})
	ids, err := queryProcessIDs(exe)
	if err == nil {
		t.Fatalf("queryProcessIDs = (%v, nil), want an error when both probes are inconclusive", ids)
	}
	if len(ids) != 0 {
		t.Fatalf("queryProcessIDs returned ids %v despite probe failure", ids)
	}
}

func TestQueryProcessIDsFallsBackToTasklist(t *testing.T) {
	const exe = "goldbar_fake_admin_scanner.exe"
	withFakeTasklist(t, func(name string) (string, error) {
		if name != exe {
			t.Errorf("tasklist queried for %q, want %q", name, exe)
		}
		return "\"goldbar_fake_admin_scanner.exe\",\"4242\",\"Console\",\"1\",\"2 K\"\r\n", nil
	})
	if ids := toolhelpProcessIDs(exe); len(ids) != 0 {
		t.Fatalf("test precondition: Toolhelp unexpectedly sees %q: %v", exe, ids)
	}
	ids, err := queryProcessIDs(exe)
	if err != nil {
		t.Fatalf("queryProcessIDs: %v", err)
	}
	if len(ids) != 1 || ids[0] != 4242 {
		t.Fatalf("queryProcessIDs via tasklist fallback = %v, want [4242]", ids)
	}
	if !isProcessRunning(exe) {
		t.Fatal("isProcessRunning should report the tasklist-detected process as running")
	}
	if got := processIDsByName(exe); len(got) != 1 || got[0] != 4242 {
		t.Fatalf("processIDsByName = %v, want [4242]", got)
	}
}

func TestQueryProcessIDsCachesTasklistWithinTTL(t *testing.T) {
	const exe = "goldbar_fake_admin_scanner.exe"
	calls := 0
	withFakeTasklist(t, func(string) (string, error) {
		calls++
		return "\"goldbar_fake_admin_scanner.exe\",\"4242\",\"Console\",\"1\",\"2 K\"\r\n", nil
	})
	for i := 0; i < 3; i++ {
		ids, err := queryProcessIDs(exe)
		if err != nil || len(ids) != 1 || ids[0] != 4242 {
			t.Fatalf("query %d = (%v, %v), want [4242]", i, ids, err)
		}
	}
	if calls != 1 {
		t.Fatalf("tasklist invoked %d times inside the cache TTL, want 1", calls)
	}
	// A termination path invalidates the cache so it observes reality.
	invalidateProcessCache()
	if _, err := queryProcessIDs(exe); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("tasklist invoked %d times after invalidation, want 2", calls)
	}
}

func TestQueryProcessIDsCachesEmptyTasklistResult(t *testing.T) {
	const exe = "goldbar_fake_absent_scanner.exe"
	calls := 0
	withFakeTasklist(t, func(string) (string, error) {
		calls++
		return gbkInfoLine, nil
	})
	for i := 0; i < 3; i++ {
		ids, err := queryProcessIDs(exe)
		if err != nil {
			t.Fatalf("query %d: %v", i, err)
		}
		if len(ids) != 0 {
			t.Fatalf("query %d = %v, want no PIDs", i, ids)
		}
	}
	if calls != 1 {
		t.Fatalf("tasklist invoked %d times for an absent process inside TTL, want 1", calls)
	}
}

func TestQueryProcessIDsDoesNotCacheTasklistFailure(t *testing.T) {
	const exe = "goldbar_fake_admin_scanner.exe"
	calls := 0
	boom := errors.New("simulated tasklist failure")
	withFakeTasklist(t, func(string) (string, error) {
		calls++
		if calls == 1 {
			return "", boom
		}
		return "\"goldbar_fake_admin_scanner.exe\",\"4242\",\"Console\",\"1\",\"2 K\"\r\n", nil
	})
	ids, err := queryProcessIDs(exe)
	if !errors.Is(err, boom) {
		t.Fatalf("queryProcessIDs error = %v, want %v", err, boom)
	}
	if len(ids) != 0 {
		t.Fatalf("failed probe returned ids %v, want none", ids)
	}
	// A failed probe must not be cached as "not running".
	ids, err = queryProcessIDs(exe)
	if err != nil {
		t.Fatalf("second query: %v", err)
	}
	if len(ids) != 1 || ids[0] != 4242 {
		t.Fatalf("second query = %v, want [4242]", ids)
	}
	if calls != 2 {
		t.Fatalf("tasklist invoked %d times, want 2", calls)
	}
}

func TestQueryProcessIDsUsesToolhelpBeforeTasklist(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Skipf("cannot locate test executable: %v", err)
	}
	name := filepath.Base(self)
	if ids := toolhelpProcessIDs(name); len(ids) == 0 {
		t.Skipf("Toolhelp cannot see the test process %q in this environment", name)
	}
	withFakeTasklist(t, func(string) (string, error) {
		t.Error("tasklist was invoked even though Toolhelp already found the process")
		return "", errors.New("must not be called")
	})
	ids, qerr := queryProcessIDs(name)
	if qerr != nil {
		t.Fatalf("queryProcessIDs(%q): %v", name, qerr)
	}
	want := uint32(os.Getpid())
	found := false
	for _, id := range ids {
		if id == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("queryProcessIDs(%q) = %v, want to include self PID %d", name, ids, want)
	}
}

// TestExecuteTasklistReal invokes the real, hidden tasklist command against
// the test's own process. It does not require administrator rights. In an
// integrity-restricted environment (e.g. a Low-integrity sandbox) tasklist
// may not list the test process; the test skips there rather than failing.
func TestExecuteTasklistReal(t *testing.T) {
	if _, err := os.Stat(tasklistExePath()); err != nil && tasklistExePath() != "tasklist.exe" {
		t.Skipf("tasklist.exe not available: %v", err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Skipf("cannot locate test executable: %v", err)
	}
	name := filepath.Base(self)
	output, runErr := executeTasklist(name)
	if runErr != nil {
		t.Skipf("tasklist unavailable in this environment: %v", runErr)
	}
	ids := parseTasklistCSV(output, name)
	want := uint32(os.Getpid())
	found := false
	for _, id := range ids {
		if id == want {
			found = true
		}
	}
	if !found {
		t.Skipf("tasklist output did not list this process (integrity-restricted environment?); output=%q", output)
	}
}
