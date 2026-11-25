package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

func TestCalendarCommands(t *testing.T) {
	a := newTestAPI(t)
	env := a.env(map[string]string{"AJS_TOKEN": a.token("team-a", auth.ScopeAdmin)})
	csv := filepath.Join(t.TempDir(), "2026.csv")
	if err := os.WriteFile(csv, []byte("date,name\n2026-01-01,Synthetic New Year\n2026-12-25,Synthetic Winter Day\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	steps := []struct {
		args       []string
		wantCode   int
		wantStdout []string
		wantStderr string
	}{
		{args: []string{"calendar", "create", "br"}, wantStdout: []string{"br", "Sat, Sun"}},
		{args: []string{"calendar", "create", "gulf", "--weekend", "fri,sat"}, wantStdout: []string{"Fri, Sat"}},
		{args: []string{"calendar", "list"}, wantStdout: []string{"br", "gulf", "holidays not entered yet"}},
		{args: []string{"calendar", "holidays", "set", "br", "--file", csv, "--year", "2026"}, wantStdout: []string{"holidays entered through 2026-12-31"}},
		{args: []string{"calendar", "show", "br", "--year", "2026"}, wantStdout: []string{
			"holidays entered through 2026-12-31", "2026-01-01  Thu  Synthetic New Year", "2026-12-25  Fri  Synthetic Winter Day",
		}},
		{args: []string{"calendar", "set-weekend", "gulf", "--weekend", "sat,sun"}, wantStdout: []string{"Sat, Sun"}},
		{args: []string{"calendar", "delete", "gulf"}, wantStdout: []string{"deleted calendar gulf"}},
		{args: []string{"calendar", "show", "gulf"}, wantCode: exitFail, wantStderr: "calendar not found"},
	}
	for _, s := range steps {
		code, stdout, stderr := runCLI(t, env, s.args...)
		if code != s.wantCode {
			t.Fatalf("%v: code %d, want %d (stderr %q)", s.args, code, s.wantCode, stderr)
		}
		for _, w := range s.wantStdout {
			if !strings.Contains(stdout, w) {
				t.Fatalf("%v: stdout %q, want it to contain %q", s.args, stdout, w)
			}
		}
		if !strings.Contains(stderr, s.wantStderr) {
			t.Fatalf("%v: stderr %q, want it to contain %q", s.args, stderr, s.wantStderr)
		}
	}

	code, stdout, _ := runCLI(t, env, "calendar", "show", "br", "--json")
	if code != exitOK {
		t.Fatalf("show --json: code %d", code)
	}
	var v calendarView
	if err := json.Unmarshal([]byte(stdout), &v); err != nil {
		t.Fatalf("show --json: %v in %q", err, stdout)
	}
	if v.Name != "br" || len(v.Holidays) != 2 || v.HolidaysThrough != "2026-12-31" {
		t.Fatalf("show --json = %+v", v)
	}
}

func TestCalendarUsage(t *testing.T) {
	a := newTestAPI(t)
	env := a.env(map[string]string{"AJS_TOKEN": a.token("team-a", auth.ScopeAdmin)})
	tests := []struct {
		name string
		args []string
	}{
		{"no subcommand", []string{"calendar"}},
		{"unknown subcommand", []string{"calendar", "rename", "br"}},
		{"holidays without set", []string{"calendar", "holidays", "br"}},
		{"set without file", []string{"calendar", "holidays", "set", "br", "--year", "2026"}},
		{"year and from", []string{"calendar", "holidays", "set", "br", "--file", "x.csv", "--year", "2026", "--from", "2026-01-01", "--to", "2026-12-31"}},
		{"neither year nor range", []string{"calendar", "holidays", "set", "br", "--file", "x.csv"}},
		{"bad year", []string{"calendar", "holidays", "set", "br", "--file", "x.csv", "--year", "26"}},
		{"bad weekday", []string{"calendar", "create", "br", "--weekend", "xyz"}},
		{"create without name", []string{"calendar", "create"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, stderr := runCLI(t, env, tt.args...)
			if code != exitUsage {
				t.Fatalf("code %d, want %d (stderr %q)", code, exitUsage, stderr)
			}
		})
	}
}

// Fixing an older year must not move the coverage date back.
func TestHolidaysSetKeepsLaterCoverage(t *testing.T) {
	a := newTestAPI(t)
	env := a.env(map[string]string{"AJS_TOKEN": a.token("team-a", auth.ScopeAdmin)})
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	y2026 := write("2026.csv", "2026-12-25,Synthetic Winter Day\n")
	y2027 := write("2027.csv", "2027-01-01,Synthetic New Year\n")
	for _, args := range [][]string{
		{"calendar", "create", "br"},
		{"calendar", "holidays", "set", "br", "--file", y2026, "--year", "2026"},
		{"calendar", "holidays", "set", "br", "--file", y2027, "--year", "2027"},
		{"calendar", "holidays", "set", "br", "--file", y2026, "--year", "2026"},
	} {
		if code, _, stderr := runCLI(t, env, args...); code != exitOK {
			t.Fatalf("%v: code %d: %s", args, code, stderr)
		}
	}
	_, stdout, _ := runCLI(t, env, "calendar", "show", "br")
	if !strings.Contains(stdout, "holidays entered through 2027-12-31") {
		t.Fatalf("coverage moved back: %q", stdout)
	}
	// An explicit --through still sets it.
	if code, _, stderr := runCLI(t, env, "calendar", "holidays", "set", "br", "--file", y2026, "--year", "2026", "--through", "2026-12-31"); code != exitOK {
		t.Fatal(stderr)
	}
	_, stdout, _ = runCLI(t, env, "calendar", "show", "br")
	if !strings.Contains(stdout, "holidays entered through 2026-12-31") {
		t.Fatalf("explicit --through ignored: %q", stdout)
	}
}

// set-weekend without --weekend is a usage error, not "no weekend".
func TestSetWeekendNeedsFlag(t *testing.T) {
	a := newTestAPI(t)
	env := a.env(map[string]string{"AJS_TOKEN": a.token("team-a", auth.ScopeAdmin)})
	if code, _, stderr := runCLI(t, env, "calendar", "create", "br"); code != exitOK {
		t.Fatal(stderr)
	}
	if code, _, _ := runCLI(t, env, "calendar", "set-weekend", "br"); code != exitUsage {
		t.Fatalf("set-weekend without --weekend: code %d, want %d", code, exitUsage)
	}
	_, stdout, _ := runCLI(t, env, "calendar", "show", "br")
	if !strings.Contains(stdout, "weekend: Sat, Sun") {
		t.Fatalf("weekend changed: %q", stdout)
	}
	if code, stdout, stderr := runCLI(t, env, "calendar", "set-weekend", "br", "--weekend", "none"); code != exitOK || !strings.Contains(stdout, "weekend: none") {
		t.Fatalf("--weekend none: code %d, %q %q", code, stdout, stderr)
	}
}

// An empty file is refused, so a wrong file can't wipe a year of holidays;
// --clear removes them on purpose.
func TestHolidaysSetEmptyFileNeedsClear(t *testing.T) {
	a := newTestAPI(t)
	env := a.env(map[string]string{"AJS_TOKEN": a.token("team-a", auth.ScopeAdmin)})
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	full := write("2026.csv", "2026-12-25,Synthetic Winter Day\n")
	for _, args := range [][]string{
		{"calendar", "create", "br"},
		{"calendar", "holidays", "set", "br", "--file", full, "--year", "2026"},
	} {
		if code, _, stderr := runCLI(t, env, args...); code != exitOK {
			t.Fatalf("%v: code %d: %s", args, code, stderr)
		}
	}
	for _, body := range []string{"", "date,name\n", "\n\n"} {
		empty := write("empty.csv", body)
		code, _, stderr := runCLI(t, env, "calendar", "holidays", "set", "br", "--file", empty, "--year", "2026")
		if code != exitUsage || !strings.Contains(stderr, "--clear") {
			t.Fatalf("file %q: code %d, stderr %q; want a usage error naming --clear", body, code, stderr)
		}
	}
	if _, stdout, _ := runCLI(t, env, "calendar", "show", "br", "--year", "2026"); !strings.Contains(stdout, "Synthetic Winter Day") {
		t.Fatalf("holidays removed by an empty file: %q", stdout)
	}
	if code, _, _ := runCLI(t, env, "calendar", "holidays", "set", "br", "--file", full, "--clear", "--year", "2026"); code != exitUsage {
		t.Fatalf("--file with --clear: code %d, want %d", code, exitUsage)
	}
	if code, _, stderr := runCLI(t, env, "calendar", "holidays", "set", "br", "--clear", "--year", "2026"); code != exitOK {
		t.Fatalf("--clear: code %d: %s", code, stderr)
	}
	if _, stdout, _ := runCLI(t, env, "calendar", "show", "br", "--year", "2026"); strings.Contains(stdout, "Synthetic Winter Day") {
		t.Fatalf("--clear kept the holidays: %q", stdout)
	}
}
