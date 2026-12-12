package handler

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/owenrumney/go-lsp/lsp"
)

func checkSource(t *testing.T, source string, cfg conventionsConfig) []conventionViolation {
	t.Helper()
	p := NewQMLParser()
	if p == nil {
		t.Fatal("grammar failed to load")
	}
	content := []byte(source)
	return checkConventions(p.ParseDetached(content).RootNode(), p.Language(), content, cfg)
}

// summarize renders violations as "<1-based line> <rule>: <message>", sorted
// by line, so expectations read like the script's report.
func summarize(violations []conventionViolation) []string {
	slices.SortStableFunc(violations, func(a, b conventionViolation) int {
		return a.rng.Start.Line - b.rng.Start.Line
	})
	out := make([]string, 0, len(violations))
	for _, v := range violations {
		out = append(out, fmt.Sprintf("%d %s: %s", v.rng.Start.Line+1, v.rule, v.msg))
	}
	return out
}

// applyFixes applies every distinct fix the violations carry.
func applyFixes(source string, violations []conventionViolation) string {
	var edits []*lsp.TextEdit
	for _, v := range violations {
		if v.fix != nil && !slices.Contains(edits, v.fix) {
			edits = append(edits, v.fix)
		}
	}
	content := []byte(source)
	slices.SortFunc(edits, func(a, b *lsp.TextEdit) int {
		return int(positionToByte(content, b.Range.Start)) - int(positionToByte(content, a.Range.Start))
	})
	for _, e := range edits {
		start, end := positionToByte(content, e.Range.Start), positionToByte(content, e.Range.End)
		content = slices.Concat(content[:start], []byte(e.NewText), content[end:])
	}
	return string(content)
}

const conformingQML = `pragma Singleton
pragma ComponentBehavior: Bound

import "widgets"
import QtQuick
import QtQuick.Controls as C
import qs.config

// The root.
Item {
    id: root

    required property int count
    enum Mode { A, B }

    signal activated(int index)

    function total() {

        return count + 1

    }

    // Size.
    width: 1
    height: {
        if (count)
            return "}"

        return "{"
    }
    contentItem: Rectangle {}
    onActivated: {

    }
    Component.onCompleted: total()
    required implicitWidth

    Behavior on width { NumberAnimation {} }

    Row { id: row; width: 1; Item {} }

    @Deprecated {}
    Rectangle {
        states: [
            State {
                name: "a"
            }
        ]
    }

    component Tile: Item {}
}
`

func TestConventionsAcceptConformingFile(t *testing.T) {
	if got := summarize(checkSource(t, conformingQML, conventionsConfig{})); len(got) != 0 {
		t.Fatalf("violations in a conforming file:\n%s", strings.Join(got, "\n"))
	}
}

func TestConventionsRules(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   []string
	}{
		{
			name:   "blank lines at start of file",
			source: "\n\n// Doc.\nItem {}\n",
			want:   []string{"1 leading-blank-line: no blank lines expected at start of file"},
		},
		{
			name:   "blank file",
			source: "\n\n",
		},
		{
			name:   "pragma after import",
			source: "import QtQuick\npragma Singleton\n\nItem {}\n",
			want:   []string{"2 file-structure: pragmas should appear before imports"},
		},
		{
			name:   "no blank between pragmas and imports",
			source: "pragma Singleton\nimport QtQuick\n\nItem {}\n",
			want:   []string{"2 file-structure: blank line expected between pragmas and imports"},
		},
		{
			name:   "two blanks between pragmas and imports",
			source: "pragma Singleton\n\n\nimport QtQuick\n\nItem {}\n",
			want:   []string{"3 file-structure: only one blank line expected between pragmas and imports"},
		},
		{
			name:   "blank within imports",
			source: "import Alpha\n\nimport Beta\n\nItem {}\n",
			want:   []string{"2 file-structure: no blank lines expected within imports"},
		},
		{
			name:   "no blank before content",
			source: "import QtQuick\nItem {}\n",
			want:   []string{"2 file-structure: blank line expected between imports and content"},
		},
		{
			name:   "two blanks before content",
			source: "pragma Singleton\n\n\nItem {}\n",
			want:   []string{"3 file-structure: only one blank line expected between pragmas and content"},
		},
		{
			name:   "leading comment counts as content",
			source: "import QtQuick\n// Doc.\nItem {}\n",
			want:   []string{"2 file-structure: blank line expected between imports and content"},
		},
		{
			name:   "QtQuick, then Qt modules, then alphabetical",
			source: "import QtQuick\nimport QtQuick.Controls\nimport QtCore\nimport Qt.labs.platform\nimport Caelestia\nimport Quickshell\nimport qs\n\nItem {}\n",
		},
		{
			name:   "imports out of order",
			source: "import Zebra\nimport \"b\"\nimport Caelestia\nimport QtCore\nimport QtQuick.Controls\nimport QtQuick\n\nItem {}\n",
			want: []string{
				"3 import-order: 'Caelestia' should appear before 'Zebra'",
				"4 import-order: 'QtCore' should appear before 'Caelestia'",
				"5 import-order: 'QtQuick.Controls' should appear before 'QtCore'",
				"6 import-order: 'QtQuick' should appear before 'QtQuick.Controls'",
			},
		},
		{
			name:   "less nested imports come first",
			source: "import Quickshell.Wayland\nimport Quickshell.Services.UPower\nimport Zebra\n\nItem {}\n",
			want:   []string{"3 import-order: 'Zebra' should appear before 'Quickshell.Services.UPower'"},
		},
		{
			name:   "section order",
			source: "Item {\n    width: 1\n\n    id: root\n\n    Item {}\n\n    signal s()\n}\n",
			want: []string{
				"4 section-order: id should appear before bindings (seen at line 2)",
				"8 section-order: signal declarations should appear before child objects (seen at line 6)",
			},
		},
		{
			name:   "missing separator",
			source: "Item {\n    id: root\n    property int a\n    property int b\n    // Why.\n    width: 1\n}\n",
			want: []string{
				"3 missing-section-separator: blank line expected between id and property declarations",
				"6 missing-section-separator: blank line expected between property declarations and bindings",
			},
		},
		{
			name:   "comment after a blank still separates",
			source: "Item {\n    width: 1\n\n    // The child.\n    Item {}\n}\n",
		},
		{
			name:   "blank lines hugging braces",
			source: "Item {\n\n    width: 1\n\n}\n",
			want: []string{
				"2 blank-after-open-brace: no blank line expected after opening brace",
				"5 blank-before-close-brace: no blank line expected before closing brace",
			},
		},
		{
			name:   "blank body reported once",
			source: "Item {\n\n}\n",
			want:   []string{"2 blank-after-open-brace: no blank line expected after opening brace"},
		},
		{
			name:   "nested objects are checked",
			source: "Item {\n    delegate: Item {\n        Item {}\n        width: 1\n    }\n    states: [\n        State {\n\n            name: \"a\"\n        }\n    ]\n}\n",
			want: []string{
				"4 section-order: bindings should appear before child objects (seen at line 3)",
				"4 missing-section-separator: blank line expected between child objects and bindings",
				"8 blank-after-open-brace: no blank line expected after opening brace",
			},
		},
		{
			name:   "string and template contents are not structure",
			source: "Item {\n    property string a: `{\n\n}\nimport x\n    id: y\n\n`\n\n    width: 1\n    text: \"} {\"\n}\n",
		},
		{
			name:   "object with a syntax error is skipped",
			source: "Item {\n    Item {}\n    width: 1 +\n}\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := summarize(checkSource(t, tt.source, conventionsConfig{})); !slices.Equal(got, tt.want) {
				t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
			}
		})
	}
}

func TestConventionsViolationSpansFirstLineOfMember(t *testing.T) {
	violations := checkSource(t, "Item {\n    Item {\n        id: a\n    }\n    width: 1\n}\n", conventionsConfig{})
	if len(violations) == 0 {
		t.Fatal("no violations")
	}
	want := lsp.Range{Start: lsp.Position{Line: 4, Character: 4}, End: lsp.Position{Line: 4, Character: 12}}
	if violations[0].rng != want {
		t.Errorf("range = %+v, want %+v", violations[0].rng, want)
	}
}

func TestConventionsCustomImportOrder(t *testing.T) {
	cfg := parseConventionsConfig("[General]\nimportOrder = QtQuick, Qt*, Quickshell, qs.config, qs\n")
	ordered := "import QtQuick\nimport QtQuick.Controls\nimport QtCore\nimport Quickshell\nimport qs.config\nimport qs.components\nimport Zebra\n\nItem {}\n"
	if got := summarize(checkSource(t, ordered, cfg)); len(got) != 0 {
		t.Errorf("configured order rejected:\n%s", strings.Join(got, "\n"))
	}

	got := summarize(checkSource(t, "import qs.components\nimport qs.config\nimport Zebra\nimport QtCore\n\nItem {}\n", cfg))
	want := []string{
		"2 import-order: 'qs.config' should appear before 'qs.components'",
		"4 import-order: 'QtCore' should appear before 'Zebra'",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestConventionsConfiguredImportOrderReplacesDefault(t *testing.T) {
	source := "import qs.utils\nimport QtCore\nimport QtQuick\nimport Zebra\n\nItem {}\n"
	if got := summarize(checkSource(t, source, conventionsConfig{importOrder: []string{"qs"}})); len(got) != 0 {
		t.Errorf("Qt modules kept their default lead:\n%s", strings.Join(got, "\n"))
	}
	if got := summarize(checkSource(t, source, conventionsConfig{})); len(got) == 0 {
		t.Error("default order accepted qs ahead of Qt modules")
	}
}

func TestConventionsImportGroupCatchAll(t *testing.T) {
	cfg := conventionsConfig{importOrder: []string{"*", "qs"}}
	if a, b := cfg.importGroup("Zebra"), cfg.importGroup("qs.utils"); a != 0 || b != 1 {
		t.Errorf("groups = %d, %d; want 0, 1", a, b)
	}
	if got := cfg.importGroup("qsx"); got != 0 {
		t.Errorf("qsx matched the qs group: %d", got)
	}
}

func TestLoadConventionsConfigSearchesUpward(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "modules", "bar")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, conventionsConfigName), []byte("importOrder=\"QtQuick,qs\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := loadConventionsConfig(filepath.Join(nested, "Bar.qml"))
	if want := []string{"QtQuick", "qs"}; !slices.Equal(got.importOrder, want) {
		t.Errorf("importOrder = %v, want %v", got.importOrder, want)
	}
	if got := loadConventionsConfig(""); got.importOrder != nil {
		t.Errorf("pathless buffer got a config: %v", got.importOrder)
	}
	if got := loadConventionsConfig("Untitled-1.qml"); got.importOrder != nil {
		t.Errorf("relative path got a config: %v", got.importOrder)
	}
}

func TestConventionsFixes(t *testing.T) {
	source := `

import QtQuick.Controls


import "b"
import QtQuick
pragma Singleton
// Doc.
Item {

    id: root
    property int a
    // Why.
    width: 1
    Item {

    }

}
`
	want := `pragma Singleton

import QtQuick
import "b"
import QtQuick.Controls

// Doc.
Item {
    id: root

    property int a

    // Why.
    width: 1

    Item {
    }
}
`
	got := applyFixes(source, checkSource(t, source, conventionsConfig{}))
	if got != want {
		t.Fatalf("fixed source:\n%s\nwant:\n%s", got, want)
	}
	if left := summarize(checkSource(t, got, conventionsConfig{})); len(left) != 0 {
		t.Errorf("violations survive the fixes:\n%s", strings.Join(left, "\n"))
	}

	crlf := strings.ReplaceAll(source, "\n", "\r\n")
	if got := applyFixes(crlf, checkSource(t, crlf, conventionsConfig{})); got != strings.ReplaceAll(want, "\n", "\r\n") {
		t.Errorf("CRLF source fixed to %q", got)
	}
}

// A client applies fix-all as one WorkspaceEdit, which must not overlap.
func TestConventionsFixAllEditsAreDisjoint(t *testing.T) {
	source := "\n\nimport QtQuick\nimport QtQml\nItem {\n\n    id: a\n    width: 1\n    Item {\n\n    }\n\n}\n"
	uri := lsp.DocumentURI("file:///Foo.qml")
	actions := conventionActions(uri, checkSource(t, source, conventionsConfig{}), lsp.Range{})
	edits := actions[len(actions)-1].Edit.Changes[uri]
	if *actions[len(actions)-1].Kind != codeActionSourceFixAll || len(edits) != 7 {
		t.Fatalf("fix-all carries %d edits, want 7", len(edits))
	}
	content := []byte(source)
	slices.SortFunc(edits, func(a, b lsp.TextEdit) int {
		return int(positionToByte(content, a.Range.Start)) - int(positionToByte(content, b.Range.Start))
	})
	for i := 1; i < len(edits); i++ {
		if positionToByte(content, edits[i-1].Range.End) > positionToByte(content, edits[i].Range.Start) {
			t.Errorf("edits overlap: %+v and %+v", edits[i-1].Range, edits[i].Range)
		}
	}
}

func TestConventionsHeaderRewriteKeepsNoIndent(t *testing.T) {
	source := "  import B\n  import A\nItem{}\n"
	want := "import A\nimport B\n\nItem{}\n"
	if got := applyFixes(source, checkSource(t, source, conventionsConfig{})); got != want {
		t.Errorf("fixed to %q, want %q", got, want)
	}
}

func TestConventionsHeaderWithCommentIsNotRewritten(t *testing.T) {
	violations := checkSource(t, "import QtQml // Needed.\nimport QtQuick\n\nItem {}\n", conventionsConfig{})
	if len(violations) != 1 || violations[0].rule != ruleImportOrder {
		t.Fatalf("violations = %v, want one import-order", summarize(violations))
	}
	if violations[0].fix != nil {
		t.Errorf("offered a rewrite across a comment: %+v", violations[0].fix)
	}
}

func producerMessages(h *Handler, path, source string) []string {
	var out []string
	for _, p := range h.diagProducers(pathToURI(path), path, source) {
		if p.source == diagSourceConventions {
			diags, _ := p.check(context.Background())
			out = append(out, messages(diags)...)
		}
	}
	return out
}

func TestConventionsProducerBuiltInUnlessProjectShipsScript(t *testing.T) {
	proj := t.TempDir()
	path := filepath.Join(proj, "Foo.qml")
	source := "import QtQuick\nItem {}\n"
	h := New(nil)
	h.qmllint = nil
	h.conventions.SetRoots([]string{proj})

	want := []string{"blank line expected between imports and content"}
	if got := producerMessages(h, path, source); !slices.Equal(got, want) {
		t.Errorf("built-in check = %v, want %v", got, want)
	}

	writeConventionsScript(t, proj, "#!/bin/sh\n"+
		`echo '{"violations":[{"line":1,"column":1,"endLine":1,"endColumn":7,"rule":"x","message":"from script"}]}' >&2`+"\n")
	if got := producerMessages(h, path, source); !slices.Equal(got, []string{"from script"}) {
		t.Errorf("with a project script = %v, want only its report", got)
	}
}

func TestCodeActionOffersConventionFixes(t *testing.T) {
	uri := pathToURI(filepath.Join(t.TempDir(), "Foo.qml"))
	h := newTestHandler(t, uri, "import QtQml\nimport QtQuick\n\nItem {\n\n    width: 1\n}\n")

	kindsAt := func(line int) []string {
		actions, err := h.CodeAction(context.Background(), &lsp.CodeActionParams{
			TextDocument: lsp.TextDocumentIdentifier{URI: uri},
			Range:        lsp.Range{Start: lsp.Position{Line: line}, End: lsp.Position{Line: line}},
		})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, a := range actions {
			if a.Title != "Add id property" {
				out = append(out, string(*a.Kind)+": "+a.Title)
			}
		}
		return out
	}

	want := []string{
		"source.organizeImports: Organize imports",
		"quickfix: Remove blank line after opening brace",
		"source.fixAll: Fix all convention violations",
	}
	if got := kindsAt(4); !slices.Equal(got, want) {
		t.Errorf("on the blank line: %v, want %v", got, want)
	}
	want = []string{
		"quickfix: Organize imports",
		"source.organizeImports: Organize imports",
		"source.fixAll: Fix all convention violations",
	}
	if got := kindsAt(1); !slices.Equal(got, want) {
		t.Errorf("on the misplaced import: %v, want %v", got, want)
	}
}

// The script reports the brace rules but its --fix leaves them alone.
func TestCodeActionOffersOnlyBraceFixesBesideProjectScript(t *testing.T) {
	proj := t.TempDir()
	writeConventionsScript(t, proj, "#!/bin/sh\n")
	uri := pathToURI(filepath.Join(proj, "Foo.qml"))
	h := newTestHandler(t, uri, "import QtQml\nimport QtQuick\nItem {\n\n    width: 1\n\n}\n")
	h.conventions = newConventionsRunner(nil)
	h.conventions.SetRoots([]string{proj})

	actions, err := h.CodeAction(context.Background(), &lsp.CodeActionParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri},
		Range:        lsp.Range{Start: lsp.Position{Line: 3}, End: lsp.Position{Line: 3}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range actions {
		if a.Title != "Add id property" {
			got = append(got, fmt.Sprintf("%s: %s (%d)", *a.Kind, a.Title, len(a.Edit.Changes[uri])))
		}
	}
	want := []string{
		"quickfix: Remove blank line after opening brace (1)",
		"source.fixAll: Fix all convention violations (2)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("actions = %v, want %v", got, want)
	}
}
