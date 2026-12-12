package handler

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// newCheckHandler stands a script in for qmllint that prints report and
// exits with status, so the findings are the built-in checks' alone whether
// or not Qt is installed.
func newCheckHandler(t *testing.T, report string, status int) *Handler {
	t.Helper()
	dir := t.TempDir()
	reportFile := filepath.Join(dir, "report")
	writeFile(t, reportFile, report)
	fake := filepath.Join(dir, "qmllint")
	writeFile(t, fake, fmt.Sprintf("#!/bin/sh\ncat %q\nexit %d\n", reportFile, status))
	if err := os.Chmod(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	h := New(nil)
	h.qmllint = &qmllintRunner{binary: fake}
	return h
}

const emptyLintReport = `{"files":[]}`

func TestCheckReportsFindings(t *testing.T) {
	root := t.TempDir()
	bad := filepath.Join(root, "ui", "Bad.qml")
	writeFile(t, bad, "import QtQuick\n\nItem {\n\n    id: root\n}\n")
	writeFile(t, filepath.Join(root, "Good.qml"), "import QtQuick\n\nItem {\n    id: root\n}\n")
	writeFile(t, filepath.Join(root, ".cache", "Hidden.qml"), "\n\nItem {\n\n}\n")
	writeFile(t, filepath.Join(root, "notes.txt"), "Item {\n\n}\n")

	h := newCheckHandler(t, emptyLintReport, 0)

	var out bytes.Buffer
	findings, err := h.Check(context.Background(), root, []string{root}, &out)
	if err != nil {
		t.Fatal(err)
	}
	want := bad + ":4:1: warning: no blank line expected after opening brace [qml-conventions/blank-after-open-brace]\n"
	if findings != 1 || out.String() != want {
		t.Errorf("findings = %d, output:\n%swant:\n%s", findings, out.String(), want)
	}
}

func TestCheckExplicitFile(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "Good.qml")
	writeFile(t, file, "import QtQuick\n\nItem {\n    id: root\n}\n")

	h := newCheckHandler(t, emptyLintReport, 0)

	var out bytes.Buffer
	findings, err := h.Check(context.Background(), root, []string{file}, &out)
	if err != nil || findings != 0 || out.Len() != 0 {
		t.Errorf("findings = %d, err = %v, output = %q", findings, err, out.String())
	}
}

func TestCheckMissingPath(t *testing.T) {
	h := newCheckHandler(t, emptyLintReport, 0)

	var out bytes.Buffer
	if _, err := h.Check(context.Background(), t.TempDir(), []string{"/nonexistent/x.qml"}, &out); err == nil {
		t.Error("expected an error for a missing path")
	}
}

func TestCheckRequiresQmllint(t *testing.T) {
	h := New(nil)
	h.qmllint = nil

	var out bytes.Buffer
	if _, err := h.Check(context.Background(), t.TempDir(), nil, &out); err == nil {
		t.Error("expected an error when qmllint is unavailable")
	}
}

func TestCheckSkipsGitIgnored(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	const violating = "import QtQuick\n\nItem {\n\n    id: root\n}\n"
	bad := filepath.Join(root, "ui", "Bad.qml")
	writeFile(t, bad, violating)
	writeFile(t, filepath.Join(root, "build", "Generated.qml"), violating)
	writeFile(t, filepath.Join(root, ".cache", "Hidden.qml"), violating)
	writeFile(t, filepath.Join(root, ".gitignore"), "build/\n")

	var out bytes.Buffer
	findings, err := newCheckHandler(t, emptyLintReport, 0).Check(context.Background(), root, []string{root}, &out)
	if err != nil {
		t.Fatal(err)
	}
	want := bad + ":4:1: warning: no blank line expected after opening brace [qml-conventions/blank-after-open-brace]\n"
	if findings != 1 || out.String() != want {
		t.Errorf("findings = %d, output:\n%swant:\n%s", findings, out.String(), want)
	}
}

func TestCheckNoFiles(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "notes.txt"), "")

	var out bytes.Buffer
	if _, err := newCheckHandler(t, emptyLintReport, 0).Check(context.Background(), root, []string{root}, &out); err == nil {
		t.Error("expected an error when there is nothing to check")
	}
}

func TestCheckFindsScriptUnderPath(t *testing.T) {
	project := t.TempDir()
	writeFile(t, filepath.Join(project, "Bad.qml"), "import QtQuick\n\nItem {\n\n    id: root\n}\n")
	script := filepath.Join(project, "scripts", "qml-lint-conventions.py")
	writeFile(t, script, "#!/bin/sh\nexit 0\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}

	// The silent script replaces the built-in check, which would report.
	var out bytes.Buffer
	findings, err := newCheckHandler(t, emptyLintReport, 0).Check(context.Background(), t.TempDir(), []string{project}, &out)
	if err != nil || findings != 0 {
		t.Errorf("findings = %d, err = %v, output = %q", findings, err, out.String())
	}
}

func TestCheckFailsWhenQmllintFails(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "Good.qml"), "import QtQuick\n\nItem {\n    id: root\n}\n")

	for _, tc := range []struct {
		report  string
		status  int
		wantErr bool
	}{
		{"", 0, true},
		{"", 139, true},
		{"Segmentation fault", 1, true},
		// qmllint exits non-zero whenever it has warnings.
		{emptyLintReport, 1, false},
	} {
		var out bytes.Buffer
		_, err := newCheckHandler(t, tc.report, tc.status).Check(context.Background(), root, []string{root}, &out)
		if (err != nil) != tc.wantErr {
			t.Errorf("report %q, status %d: err = %v, wantErr %v", tc.report, tc.status, err, tc.wantErr)
		}
	}
}
