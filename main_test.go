package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCheckImportOptions(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ARGS", filepath.Join(dir, "args"))
	for name, content := range map[string]string{
		"qmllint-qt6": `#!/bin/sh
printf '%s\n' "$@" > "$ARGS"
echo '{"files":[]}'
`,
		"Main.qml":             "import QtQuick\n\nItem {}\n",
		".qmlls.ini":           "buildDir=default\n",
		"generated/.qmlls.ini": "[General]\nbuildDir=vfs\nimportPaths=\"build/qml:/qt/qml\"\n",
	} {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	defaults := []string{"-I", filepath.Join(dir, "default")}
	override := []string{"-I", filepath.Join(dir, "generated/vfs"), "-I", filepath.Join(dir, "generated/build/qml"), "-I", "/qt/qml"}
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{nil, defaults},
		{[]string{"-b"}, append([]string{"--bare"}, defaults...)},
		{[]string{"--bare"}, append([]string{"--bare"}, defaults...)},
		{[]string{"--qmlls-ini", "generated/.qmlls.ini"}, override},
		{[]string{"--bare", "--qmlls-ini", "generated/.qmlls.ini"}, append([]string{"--bare"}, override...)},
	} {
		if status := check(append(tc.args, "Main.qml")); status != 0 {
			t.Fatalf("check %v: exit %d", tc.args, status)
		}
		got, err := os.ReadFile("args")
		if err != nil {
			t.Fatal(err)
		}
		args := strings.Split(strings.TrimSuffix(string(got), "\n"), "\n")
		want := append([]string{"--json", "-"}, tc.want...)
		// The final argument is the temporary QML file.
		if !slices.Equal(args[:len(args)-1], want) {
			t.Errorf("check %v: qmllint args %q, want %q before file", tc.args, args, want)
		}
	}
	if status := check([]string{"--qmlls-ini", "missing.ini", "Main.qml"}); status != 2 {
		t.Errorf("missing override: exit %d, want 2", status)
	}
}
