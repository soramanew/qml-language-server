package handler

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/odvcencio/gotreesitter"
	"github.com/owenrumney/go-lsp/lsp"
)

// conventionsConfigName is the per-project file that tunes the in-process
// conventions check. It is looked up from the checked file's directory
// upward, like .editorconfig.
const conventionsConfigName = ".qmlconventions.ini"

// conventionsConfig is the parsed .qmlconventions.ini.
type conventionsConfig struct {
	// importOrder lists module patterns in the order their imports should
	// appear.
	importOrder []string
}

// loadConventionsConfig reads the nearest .qmlconventions.ini at or above
// filePath's directory. No file, or an unreadable one, is the zero config.
func loadConventionsConfig(filePath string) conventionsConfig {
	if !filepath.IsAbs(filePath) {
		return conventionsConfig{}
	}
	for dir := filepath.Dir(filePath); ; dir = filepath.Dir(dir) {
		if data, err := os.ReadFile(filepath.Join(dir, conventionsConfigName)); err == nil {
			return parseConventionsConfig(string(data))
		}
		if dir == filepath.Dir(dir) {
			return conventionsConfig{}
		}
	}
}

func parseConventionsConfig(text string) conventionsConfig {
	var cfg conventionsConfig
	for line := range strings.SplitSeq(text, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "importOrder" {
			continue
		}
		for pattern := range strings.SplitSeq(value, ",") {
			if pattern = strings.Trim(strings.TrimSpace(pattern), `"`); pattern != "" {
				cfg.importOrder = append(cfg.importOrder, pattern)
			}
		}
	}
	return cfg
}

// defaultImportOrder applies when the config sets no importOrder; one that
// does replaces it outright.
var defaultImportOrder = []string{"QtQuick", "Qt*"}

// importGroup ranks module by the pattern that best matches it; unmatched
// modules sort after every listed group.
func (c conventionsConfig) importGroup(module string) int {
	patterns := c.importOrder
	if len(patterns) == 0 {
		patterns = defaultImportOrder
	}
	if group, ok := matchImportOrder(patterns, module); ok {
		return group
	}
	return len(patterns)
}

// matchImportOrder returns the index of the pattern that best matches module.
// A pattern matches the module itself and its submodules (`QtQuick` covers
// `QtQuick.Controls`), or any module with that prefix when it ends in `*`.
// The longest match wins, so `qs.config` beats `qs` and a bare `*` takes
// everything unlisted.
func matchImportOrder(patterns []string, module string) (int, bool) {
	group, matched := 0, -1
	for i, pattern := range patterns {
		prefix, wildcard := strings.CutSuffix(pattern, "*")
		rest, ok := strings.CutPrefix(module, prefix)
		if !ok || len(prefix) <= matched {
			continue
		}
		if wildcard || rest == "" || rest[0] == '.' {
			group, matched = i, len(prefix)
		}
	}
	return group, matched >= 0
}

// compareImports orders two module names: by configured group, then less
// nested first, then alphabetically (byte order, so capitalised modules come
// first).
func (c conventionsConfig) compareImports(a, b string) int {
	if d := c.importGroup(a) - c.importGroup(b); d != 0 {
		return d
	}
	if d := strings.Count(a, ".") - strings.Count(b, "."); d != 0 {
		return d
	}
	return strings.Compare(a, b)
}

// qmlSection is where a member belongs within a QML object, in the order the
// Qt coding conventions want the sections to appear.
type qmlSection int

const (
	sectionID qmlSection = iota
	sectionProperty
	sectionSignal
	sectionFunction
	sectionBinding
	sectionChild
	sectionComponent
)

var sectionNames = [...]string{
	sectionID:        "id",
	sectionProperty:  "property declarations",
	sectionSignal:    "signal declarations",
	sectionFunction:  "functions",
	sectionBinding:   "bindings",
	sectionChild:     "child objects",
	sectionComponent: "component definitions",
}

const (
	ruleLeadingBlank     = "leading-blank-line"
	ruleFileStructure    = "file-structure"
	ruleImportOrder      = "import-order"
	ruleSectionOrder     = "section-order"
	ruleSectionSeparator = "missing-section-separator"
	ruleBlankAfterOpen   = "blank-after-open-brace"
	ruleBlankBeforeClose = "blank-before-close-brace"
)

// conventionViolation is one finding. fix is nil when the violation has to be
// resolved by hand; every header violation shares one fix, the rewrite of the
// whole pragma/import block.
type conventionViolation struct {
	rng  lsp.Range
	rule string
	msg  string
	fix  *lsp.TextEdit
}

type conventionsChecker struct {
	lang       *gotreesitter.Language
	content    []byte
	lines      []string
	eol        string
	cfg        conventionsConfig
	violations []conventionViolation
}

// checkConventions walks a parsed QML document and reports where it departs
// from the Qt coding conventions. Objects containing a syntax error are
// skipped: tree-sitter's recovery makes their member list unreliable.
func checkConventions(root *gotreesitter.Node, lang *gotreesitter.Language, content []byte, cfg conventionsConfig) []conventionViolation {
	if root == nil || root.Type(lang) != "program" {
		return nil
	}
	c := &conventionsChecker{
		lang:    lang,
		content: content,
		lines:   strings.Split(string(content), "\n"),
		eol:     "\n",
		cfg:     cfg,
	}
	if bytes.Contains(content, []byte("\r\n")) {
		c.eol = "\r\n"
	}
	c.checkLeadingBlank()
	c.checkHeader(root)
	walkTree(root, func(n *gotreesitter.Node) bool {
		if n.Type(lang) == "ui_object_initializer" && !n.HasError() {
			c.checkObject(n)
		}
		return true
	})
	return c.violations
}

func (c *conventionsChecker) report(rng lsp.Range, rule string, fix *lsp.TextEdit, format string, args ...any) {
	c.violations = append(c.violations, conventionViolation{rng: rng, rule: rule, msg: fmt.Sprintf(format, args...), fix: fix})
}

func (c *conventionsChecker) blank(row int) bool {
	return row >= 0 && row < len(c.lines) && strings.TrimSpace(c.lines[row]) == ""
}

// blankRows returns the blank rows strictly between two rows.
func (c *conventionsChecker) blankRows(after, before int) []int {
	var rows []int
	for row := after + 1; row < before; row++ {
		if c.blank(row) {
			rows = append(rows, row)
		}
	}
	return rows
}

// rowRange spans a whole row, which for a blank one is all there is to mark.
func (c *conventionsChecker) rowRange(row int) lsp.Range {
	return lsp.Range{Start: lsp.Position{Line: row}, End: lsp.Position{Line: row, Character: len(strings.TrimRight(c.lines[row], "\r"))}}
}

// nodeLineRange spans a node's first line only, so a violation on a
// many-line object doesn't underline its whole body.
func (c *conventionsChecker) nodeLineRange(n *gotreesitter.Node) lsp.Range {
	start, end := n.StartPoint(), n.EndPoint()
	endCol := int(end.Column)
	if end.Row != start.Row {
		endCol = len(strings.TrimRight(c.lines[start.Row], " \t\r"))
	}
	return lsp.Range{
		Start: lsp.Position{Line: int(start.Row), Character: int(start.Column)},
		End:   lsp.Position{Line: int(start.Row), Character: endCol},
	}
}

func (c *conventionsChecker) isComment(n *gotreesitter.Node) bool {
	return n.Type(c.lang) == "comment"
}

// endRow is the row a node's own content ends on. The grammar folds a comment
// that follows a statement into that statement's node, which would otherwise
// stretch it over lines that belong to whatever comes next.
func (c *conventionsChecker) endRow(n *gotreesitter.Node) int {
	for i := n.ChildCount() - 1; i >= 0; i-- {
		if child := n.Child(i); !c.isComment(child) {
			return c.endRow(child)
		}
	}
	return int(n.EndPoint().Row)
}

func (c *conventionsChecker) hasComment(n *gotreesitter.Node) bool {
	found := false
	walkTree(n, func(n *gotreesitter.Node) bool {
		found = found || c.isComment(n)
		return !found
	})
	return found
}

// deleteRows removes whole rows, from the start of `from` up to the start of
// `to`.
func deleteRows(from, to int) *lsp.TextEdit {
	return &lsp.TextEdit{Range: lsp.Range{Start: lsp.Position{Line: from}, End: lsp.Position{Line: to}}}
}

func (c *conventionsChecker) checkLeadingBlank() {
	first := 0
	for c.blank(first) {
		first++
	}
	if first > 0 && first < len(c.lines) {
		c.report(c.rowRange(0), ruleLeadingBlank, deleteRows(0, first), "no blank lines expected at start of file")
	}
}

// checkHeader checks the pragma/import block: pragmas first, one blank line,
// imports in order with no gaps, one blank line, then the content.
func (c *conventionsChecker) checkHeader(root *gotreesitter.Node) {
	var pragmas, imports []*gotreesitter.Node
	var content *gotreesitter.Node
	commented := false
	first, last := -1, -1
	for i := 0; i < root.ChildCount(); i++ {
		child := root.Child(i)
		switch child.Type(c.lang) {
		case "ui_pragma":
			pragmas = append(pragmas, child)
		case "ui_import":
			imports = append(imports, child)
		case "comment":
			continue
		default:
			if child.IsError() {
				return
			}
			continue
		}
		if child.HasError() {
			return
		}
		if first < 0 {
			first = i
		}
		last = i
	}
	if first < 0 {
		return
	}
	lastRow := c.endRow(root.Child(last))
	for i := first; i < root.ChildCount(); i++ {
		child := root.Child(i)
		if i > last && int(child.StartPoint().Row) > lastRow {
			content = child
			break
		}
		commented = commented || c.hasComment(child)
	}
	if content == nil {
		return
	}

	fix := c.headerFix(pragmas, imports, root.Child(first), content, commented)

	if len(pragmas) > 0 && len(imports) > 0 {
		lastPragma, firstImport := pragmas[len(pragmas)-1], imports[0]
		if lastPragma.StartByte() > firstImport.StartByte() {
			c.report(c.nodeLineRange(lastPragma), ruleFileStructure, fix, "pragmas should appear before imports")
		} else {
			c.checkHeaderGap(c.endRow(lastPragma), firstImport, "pragmas and imports", fix)
		}
	}
	for i := 1; i < len(imports); i++ {
		for _, row := range c.blankRows(c.endRow(imports[i-1]), int(imports[i].StartPoint().Row)) {
			c.report(c.rowRange(row), ruleFileStructure, fix, "no blank lines expected within imports")
		}
	}
	label := "imports and content"
	if len(imports) == 0 {
		label = "pragmas and content"
	}
	c.checkHeaderGap(lastRow, content, label, fix)

	var prev string
	for _, imp := range imports {
		module, ok := c.importModule(imp)
		if !ok {
			continue
		}
		if prev != "" && c.cfg.compareImports(module, prev) < 0 {
			c.report(c.nodeLineRange(imp), ruleImportOrder, fix, "'%s' should appear before '%s'", module, prev)
		}
		prev = module
	}
}

// checkHeaderGap wants exactly one blank line between row `after` and `next`.
func (c *conventionsChecker) checkHeaderGap(after int, next *gotreesitter.Node, label string, fix *lsp.TextEdit) {
	nextRow := int(next.StartPoint().Row)
	if nextRow <= after {
		return
	}
	switch blanks := c.blankRows(after, nextRow); {
	case len(blanks) == 0:
		c.report(c.nodeLineRange(next), ruleFileStructure, fix, "blank line expected between %s", label)
	case len(blanks) > 1:
		c.report(c.rowRange(blanks[1]), ruleFileStructure, fix, "only one blank line expected between %s", label)
	}
}

// importModule returns the module an import names. Path imports
// (`import "dir"`) have no module and take no part in ordering.
func (c *conventionsChecker) importModule(imp *gotreesitter.Node) (string, bool) {
	source := imp.ChildByFieldName("source", c.lang)
	if source == nil || source.Type(c.lang) == "string" {
		return "", false
	}
	return source.Text(c.content), true
}

// headerFix rewrites everything from the first pragma/import up to the
// content into canonical form. Module imports are sorted among themselves,
// leaving path imports in the slots they hold. Returns nil when the header is
// already canonical, or holds a comment the rewrite would have to guess a
// place for.
func (c *conventionsChecker) headerFix(pragmas, imports []*gotreesitter.Node, first, content *gotreesitter.Node, commented bool) *lsp.TextEdit {
	if commented {
		return nil
	}
	var modules []*gotreesitter.Node
	for _, imp := range imports {
		if _, ok := c.importModule(imp); ok {
			modules = append(modules, imp)
		}
	}
	slices.SortStableFunc(modules, func(a, b *gotreesitter.Node) int {
		moduleA, _ := c.importModule(a)
		moduleB, _ := c.importModule(b)
		return c.cfg.compareImports(moduleA, moduleB)
	})

	var blocks []string
	if len(pragmas) > 0 {
		lines := make([]string, 0, len(pragmas))
		for _, p := range pragmas {
			lines = append(lines, p.Text(c.content))
		}
		blocks = append(blocks, strings.Join(lines, c.eol))
	}
	if len(imports) > 0 {
		lines := make([]string, 0, len(imports))
		for _, imp := range imports {
			if _, ok := c.importModule(imp); ok {
				imp, modules = modules[0], modules[1:]
			}
			lines = append(lines, imp.Text(c.content))
		}
		blocks = append(blocks, strings.Join(lines, c.eol))
	}
	fixed := strings.Join(blocks, c.eol+c.eol) + c.eol + c.eol

	start := first.StartByte() - first.StartPoint().Column
	end := content.StartByte() - content.StartPoint().Column
	if fixed == string(c.content[start:end]) {
		return nil
	}
	return &lsp.TextEdit{
		Range: lsp.Range{
			Start: lsp.Position{Line: int(first.StartPoint().Row)},
			End:   lsp.Position{Line: int(content.StartPoint().Row)},
		},
		NewText: fixed,
	}
}

// checkObject checks one object body: no blank line hugging either brace,
// members grouped into sections in the conventional order, and a blank line
// wherever the section changes.
func (c *conventionsChecker) checkObject(init *gotreesitter.Node) {
	count := init.ChildCount()
	if count < 2 {
		return
	}
	openRow, closeRow := int(init.StartPoint().Row), int(init.EndPoint().Row)

	if afterOpen := int(init.Child(1).StartPoint().Row); afterOpen > openRow && c.blank(openRow+1) {
		c.report(c.rowRange(openRow+1), ruleBlankAfterOpen, deleteRows(openRow+1, afterOpen), "no blank line expected after opening brace")
	}
	// A body that is blank throughout was reported from the opening brace.
	if beforeClose := c.endRow(init.Child(count - 2)); count > 2 && beforeClose < closeRow-1 && c.blank(closeRow-1) {
		firstBlank := closeRow - 1
		for c.blank(firstBlank - 1) {
			firstBlank--
		}
		c.report(c.nodeLineRange(init.Child(count-1)), ruleBlankBeforeClose, deleteRows(firstBlank, closeRow), "no blank line expected before closing brace")
	}

	var (
		prev             *gotreesitter.Node
		prevSection      qmlSection
		latest           qmlSection
		latestLine       int
		haveLatestMember bool
	)
	for i := 1; i < count-1; i++ {
		member := init.Child(i)
		section, ok := c.memberSection(member)
		if !ok {
			continue
		}
		startRow := int(member.StartPoint().Row)

		if haveLatestMember && section < latest {
			c.report(c.nodeLineRange(member), ruleSectionOrder, nil, "%s should appear before %s (seen at line %d)",
				sectionNames[section], sectionNames[latest], latestLine)
		}
		if prev != nil && section != prevSection {
			// Members sharing a line are a deliberate one-liner.
			if prevEnd := c.endRow(prev); startRow > prevEnd && len(c.blankRows(prevEnd, startRow)) == 0 {
				insert := &lsp.TextEdit{
					Range:   lsp.Range{Start: lsp.Position{Line: prevEnd + 1}, End: lsp.Position{Line: prevEnd + 1}},
					NewText: c.eol,
				}
				c.report(c.nodeLineRange(member), ruleSectionSeparator, insert, "blank line expected between %s and %s",
					sectionNames[prevSection], sectionNames[section])
			}
		}

		if !haveLatestMember || section > latest {
			latest, latestLine, haveLatestMember = section, startRow+1, true
		}
		prev, prevSection = member, section
	}
}

// memberSection classifies a child of an object body. Comments and anything
// the conventions say nothing about report false.
func (c *conventionsChecker) memberSection(member *gotreesitter.Node) (qmlSection, bool) {
	if member.Type(c.lang) == "ui_annotated_object_member" {
		if member = member.ChildByFieldName("definition", c.lang); member == nil {
			return 0, false
		}
	}
	switch member.Type(c.lang) {
	case "ui_binding":
		if name := member.ChildByFieldName("name", c.lang); name != nil && name.Text(c.content) == "id" {
			return sectionID, true
		}
		return sectionBinding, true
	case "ui_property", "enum_declaration":
		return sectionProperty, true
	case "ui_signal":
		return sectionSignal, true
	case "function_declaration", "generator_function_declaration":
		return sectionFunction, true
	case "ui_object_definition", "ui_object_definition_binding":
		return sectionChild, true
	case "ui_inline_component":
		return sectionComponent, true
	}
	return 0, false
}

// violationDiagnostics converts violations into warning diagnostics —
// every one is a style nit, as with the script.
func violationDiagnostics(violations []conventionViolation) []lsp.Diagnostic {
	severity := lsp.SeverityWarning
	diags := make([]lsp.Diagnostic, 0, len(violations))
	for _, v := range violations {
		diags = append(diags, lsp.Diagnostic{
			Range:    v.rng,
			Severity: &severity,
			Source:   diagSourceConventions,
			Code:     ruleCode(v.rule),
			Message:  v.msg,
		})
	}
	return diags
}

// conventionViolations checks source, the buffer of the file at path, and
// returns the violations whose fixes are this server's to offer. It parses its
// own tree: the cached one may belong to a newer or older buffer, and its
// positions would then index past the end of this one.
func (h *Handler) conventionViolations(path, source string) []conventionViolation {
	if h.parser == nil {
		return nil
	}
	content := []byte(source)
	tree := h.parser.ParseDetached(content)
	if tree == nil {
		return nil
	}
	return checkConventions(tree.RootNode(), h.parser.Language(), content, loadConventionsConfig(path))
}

// fixableViolations narrows conventionViolations to the fixes this server
// owns. A project script reports by its own rules and fixes most of them on
// save; only the brace rules, which it cannot fix, are left for us.
func (h *Handler) fixableViolations(path, source string) []conventionViolation {
	violations := h.conventionViolations(path, source)
	if h.conventions.findScript() == "" {
		return violations
	}
	return slices.DeleteFunc(violations, func(v conventionViolation) bool {
		return v.rule != ruleBlankAfterOpen && v.rule != ruleBlankBeforeClose
	})
}

// formatConventions applies every fix except the import-block rewrite, which
// stays an explicit organize-imports action.
func (h *Handler) formatConventions(path, source string) string {
	var edits []*lsp.TextEdit
	for _, v := range h.fixableViolations(path, source) {
		if v.fix != nil && conventionFixTitles[v.rule] != organizeImportsTitle {
			edits = append(edits, v.fix)
		}
	}
	// Last edit first, so earlier positions stay valid.
	slices.SortFunc(edits, func(a, b *lsp.TextEdit) int {
		if d := b.Range.Start.Line - a.Range.Start.Line; d != 0 {
			return d
		}
		return b.Range.Start.Character - a.Range.Start.Character
	})
	content := []byte(source)
	for _, e := range edits {
		start, end := positionToByte(content, e.Range.Start), positionToByte(content, e.Range.End)
		content = slices.Concat(content[:start], []byte(e.NewText), content[end:])
	}
	return string(content)
}

// codeActionSourceFixAll is the kind editors request to fix a file on save.
const codeActionSourceFixAll lsp.CodeActionKind = "source.fixAll"

const organizeImportsTitle = "Organize imports"

var conventionFixTitles = map[string]string{
	ruleLeadingBlank:     "Remove leading blank lines",
	ruleFileStructure:    organizeImportsTitle,
	ruleImportOrder:      organizeImportsTitle,
	ruleSectionSeparator: "Insert blank line between sections",
	ruleBlankAfterOpen:   "Remove blank line after opening brace",
	ruleBlankBeforeClose: "Remove blank line before closing brace",
}

// conventionActions offers the fixes the violations carry: a quick fix for
// each one touching rng, the header rewrite as organize-imports, and all of
// them together as fix-all.
func conventionActions(uri lsp.DocumentURI, violations []conventionViolation, rng lsp.Range) []lsp.CodeAction {
	type fixUse struct {
		rule    string
		inRange bool
	}
	uses := make(map[*lsp.TextEdit]*fixUse)
	var fixes []*lsp.TextEdit
	for _, v := range violations {
		if v.fix == nil {
			continue
		}
		use, ok := uses[v.fix]
		if !ok {
			use = &fixUse{rule: v.rule}
			uses[v.fix] = use
			fixes = append(fixes, v.fix)
		}
		use.inRange = use.inRange || (v.rng.Start.Line <= rng.End.Line && rng.Start.Line <= v.rng.End.Line)
	}

	action := func(title string, kind lsp.CodeActionKind, edits ...lsp.TextEdit) lsp.CodeAction {
		return lsp.CodeAction{
			Title: title,
			Kind:  &kind,
			Edit:  &lsp.WorkspaceEdit{Changes: map[lsp.DocumentURI][]lsp.TextEdit{uri: edits}},
		}
	}
	var actions []lsp.CodeAction
	all := make([]lsp.TextEdit, 0, len(fixes))
	for _, fix := range fixes {
		use := uses[fix]
		title := conventionFixTitles[use.rule]
		all = append(all, *fix)
		if use.inRange {
			actions = append(actions, action(title, lsp.CodeActionQuickFix, *fix))
		}
		if title == organizeImportsTitle {
			actions = append(actions, action(title, lsp.CodeActionSourceOrganizeImports, *fix))
		}
	}
	if len(all) > 0 {
		actions = append(actions, action("Fix all convention violations", codeActionSourceFixAll, all...))
	}
	return actions
}
