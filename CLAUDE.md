# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Overview

A Go-based Language Server Protocol implementation for QML (Qt Meta-Object Language). The binary speaks LSP over stdio and is intended to be launched by editors (VS Code, Neovim, etc.).

## Commands

- `make build` — compile to `./lexim` with version ldflags
- `make test` / `go test -v -race ./...` — full test suite
- `go test -v -run TestName ./handler` — run a single test
- `make lint` — `golangci-lint run ./...`
- `make coverage` — writes `coverage.out` / `coverage.html`
- `make install` — builds and installs to `~/.local/bin`

Requires Go 1.26.1+ (see `go.mod`).

## Architecture

### Entry point & server lifecycle
`main.go` constructs a `handler.Handler` and calls `Serve`, which wires the `owenrumney/go-lsp` server to stdio. `Handler.Initialize` (handler/handler.go) is the source of truth for advertised LSP capabilities — add a new capability here when implementing a new feature.

### Handler package (`handler/`)
One file per LSP feature (`hover.go`, `completion.go`, `definition.go`, `references.go`, `diagnostics.go`, `symbols.go`, `codeactions.go`, `rename.go`, `signature.go`, `inlayhints.go`). All share:

- `Handler.documents` — `map[DocumentURI]string` kept in sync by `DidOpen`/`DidChange`/`DidSave`/`DidClose`.
- `Handler.parser` (`*QMLParser`, `parser.go`) — wraps gotreesitter. Maintains a per-URI `*gotreesitter.Tree`, reparses incrementally via `ParseIncremental` when a previous tree exists.
- `Handler.workspace` (`*workspaceIndex`, `workspace.go`) — scans workspace roots for `*.qml` files at startup so user-defined components show up in the symbol registry (used for hover and go-to-definition).
- `Handler.qmlls` (`*qmllsClient`, `qmlls_client.go`) — a thin LSP client that speaks stdio to Qt's own `qmlls` subprocess. Completion is the only request we forward; document lifecycle notifications (`didOpen`/`didChange`/`didClose`/`didSave`) are mirrored to keep qmlls' view of every open file in sync with ours. When the `qmlls` binary isn't installed the client is nil and `Completion` returns an empty list — the server stays functional for every other feature.
- `positions.go` — `positionToByte` / `byteOffsetToPosition` convert between LSP `Position` (line/char) and tree-sitter byte offsets, and `findSmallestNodeAt` resolves a cursor position to an AST node. Use these helpers from feature code.
- `types.go` — thin accessors around the flat symbol registry (`registryTypeInfo` / `registryPropertyInfo`). No per-type property catalog and no inheritance graph are tracked in-process anymore; qmlls owns all of that.
- `registry.go` — process-wide `QMLSymbol` registry. `registerKeywords` and `registerJSBuiltins` seed keywords and JS/Qt globals so hover has something to show for them. Type/module entries are added at runtime by `qmltypes_discovery.go`.
- `qmltypes_parser.go` + `qmltypes_types.go` — recursive descent parser for Qt's `.qmltypes` DSL format, producing structured Go types for components, properties, signals, methods, and enums.
- `qmldir_parser.go` — parses `qmldir` files to discover module name and path to `.qmltypes`.
- `qmltypes_discovery.go` — at startup, walks Qt install dirs and `QML_IMPORT_PATH` to find and parse every module's type info, then registers each exported type and its module in the flat symbol registry (for hover) and each public method in `functionSignatures` (for signature help). Property catalogs and inheritance chains are intentionally not built — completion is qmlls' responsibility.
- `completion.go` — a two-line handler that proxies `textDocument/completion` to `Handler.qmlls`. There is no in-process completion logic.
- `diagnostics.go` — `collectDiagnostics` is a no-op. Tree-sitter's error recovery cascades one typo into a screen full of ERROR nodes, so we rely on qmllint (when installed) for syntax feedback instead of relaying tree-sitter errors.

### Grammar package (`grammars/`)
Loads the QML tree-sitter grammar into `gotreesitter`. Two embedded assets are combined at startup by `QmljsLanguage()` (grammars/loader.go):

1. `qmljs.grammar.json` — run through `grammargen.ImportGrammarJSON` + `GenerateLanguage` to build the parse tables in pure Go.
2. `grammar_blobs/qmljs.bin` — a gzipped gob-encoded reference `Language`; used only to copy the external-scanner ordering via `AdaptExternalScannerByExternalOrder`.
3. `qmljs_scanner.go` — hand-written Go port of the tree-sitter-qmljs external scanner (automatic semicolon insertion, template literals, regex). Registered via `grammars.RegisterExternalScanner` before the language is detected.

Query files in `grammars/queries/` (`highlights.scm`, `locals.scm`) are embedded and used for highlighting; highlights inherit from the `javascript` query set.

### Diagnostics
Tree-sitter-derived diagnostics are disabled (`collectDiagnostics` is a no-op); diagnostics come from qmllint for syntax and semantics, the conventions check (in-process, or the project's own script) and the project's translation script — delivered via the **push** model only (`textDocument/publishDiagnostics`). We deliberately do **not** implement `textDocument/diagnostic` (pull) — qmllint is async and can take >1s, and a synchronous pull would either block or return nothing and then overwrite whatever we had just pushed. Because go-lsp auto-advertises `DiagnosticProvider` whenever the handler implements `DocumentDiagnostic`, removing that method is the on/off switch; don't add it back without also serving cached lint results synchronously. qmllint itself has no stdin mode — `--json -` directs its JSON report to stdout, not source input — so `stageLintBuffer` writes the in-memory buffer to a hidden `.qmllsbuf-*.qml` beside the real file and hands that path to qmllint, then removes it after. Writing in the same directory (rather than /tmp) preserves qmllint's implicit-module resolution of sibling components; the dot-prefix guarantees the scratch file can never be interpreted as a QML component (component filenames must start with uppercase). `handler.startDiagnostics` runs immediately on `DidOpen`/`DidSave`; on `DidChange`, `handler.scheduleDiagnostics` defers the round behind a 400ms debounce (`qmllintDebounce`). `DidChange` only calls `reparse` — it does not publish diagnostics — so the editor keeps showing the last qmllint results until the scheduled run replaces them, avoiding a per-keystroke "blank-then-refill" flash. `publishDiagnostics` always normalizes `nil` to `[]lsp.Diagnostic{}` before sending — do not remove that, empty-vs-nil matters for some LSP clients.

**Nothing before `initialized`.** `publishDiagnostics` drops everything until the handshake completes: a notification that reaches the client before it has processed our initialize response is a protocol violation, and Node-based clients respond by destroying the connection (the next request then fails with "Cannot call write after a stream was destroyed"). go-lsp registers its own no-op for the `initialized` notification and never dispatches to `Handler.Initialized`, so `Serve` claims the method explicitly — **don't remove that override**, without it the handshake is never marked complete and every diagnostic is dropped. `markInitialized` flushes whatever was cached in the meantime, and a `initFallback` timer (2s) opens the gate anyway for a client that never sends `initialized`. `TestDiagnosticsReachClientAfterHandshake` drives a real handshake over a pipe (via `Handler.serve`, the injectable-transport form of `Serve`) and asserts both halves.

**Multiple producers, one list.** There are three diagnostic producers (qmllint, the conventions check and the translation checker) and `publishDiagnostics` replaces the client's *entire* list for a URI, so no producer may publish on its own — whichever finished last would erase the others' findings. Every producer instead calls `h.setDiagnostics(uri, source, diags)`, which caches the result under that source key in `h.diagBySource` and publishes the union in `diagSources` order. Add a new producer by adding its source constant to `diagSources` and an entry to `Handler.diagProducers`, which describes each checker as a `{source, timeout, check}` triple that `startDiagnostics` fans out over; never call `publishDiagnostics` directly from a producer. `clearDiagnostics` (DidClose) drops the whole cache entry so a reopened file doesn't inherit stale findings.

`startDiagnostics` runs every available producer concurrently under one cancellable `diagnosticRun` per URI, so the slow tool never delays the fast one's findings; `scheduleDiagnostics` is the debounced form and `cancelDiagnostics` kills a pending or in-flight round. A cancelled round leaves the cache alone on purpose — stale-but-present beats blanking the editor until the next round lands.

### Batch check (`lexim check`)
`main.go` routes `lexim check [paths...]` to `Handler.Check` (`handler/check.go`), the CI entry point. `qmlFiles` expands the paths: an explicit file is taken as given, a directory contributes what `git ls-files --cached --others --exclude-standard` lists in it (so gitignored build output stays out), falling back to a plain walk outside a repository or without git; hidden entries are skipped either way, which also keeps a live editor's `.qmllsbuf-*` scratch files out. It reads each file from disk and runs it through `diagProducers` — the same producers, timeouts and script-vs-built-in precedence as an editor round, so the two cannot drift. The workspace roots are the working directory followed by each directory argument, so the project scripts are found from either. An empty file list is an error (exit 2), for the same reason as a missing qmllint. Nothing touches the LSP server or the diagnostic cache. A missing qmllint, a producer that times out, or a producer that returns an error (`diagProducer.check` returns one; today only qmllint does, for a crash or a report that is empty or not JSON) is an error (exit 2), not an empty result, since silence would read as a pass. Editor rounds ignore that error. Exit 1 on any finding regardless of severity.

### Completion
Completion is delegated wholesale to Qt's `qmlls`. We never generate completion items in-process — no keyword lists, no property catalogs, no id-scope walking. Adding anything to `completion.go` beyond "ask qmlls" is a regression.

### Formatting
Layout is delegated to Qt's `qmlformat` via `handler/qmlformat.go`. Each request writes the current document to a temp file, runs qmlformat, then passes its output through `formatConventions` and returns the result as a single whole-document TextEdit. Do not add an in-process formatter — qmlformat is the source of truth for layout.

`formatConventions` applies the conventions fixes (see **Built-in conventions check**), which only add or remove blank lines, so formatting is where they are meant to be applied. The import-block rewrite is deliberately left out: reordering imports stays an explicit `source.organizeImports` action. When qmlformat is missing or fails, the fixes apply to the buffer as it is, so the formatting capability is advertised whenever the parser loaded.

### Project scripts
Two per-project Python scripts, if a workspace root ships them, feed diagnostics alongside qmllint. Both are found by path only — no contents or shebang check — so a project can swap in anything speaking the same flags. `handler/scriptcheck.go` holds what they share: `scriptLocator` (root search, and `checkBuffer`, which pipes the unsaved buffer in on stdin and hands back the stderr report), plus `scriptRange`, `reportedRange` and `ruleCode`. Both write their report to **stderr** — stdout is reserved for fixed source — and both exit non-zero on a finding, so the runners ignore exit status and key off parseable JSON.

**Positions.** Both scripts report a full range — `line`/`column`/`endLine`/`endColumn`, 1-based with an exclusive end, i.e. an LSP range in 1-based clothing — so both report types embed `scriptRange` and both runners convert it with `reportedRange`. Each script picks its own extent and we don't second-guess it: the conventions script spans the offending line's content (so the range skips the indent), trs-check spans the offending call. Earlier revisions of the scripts reported a line only, then a line and column; the whole-line and start-column-to-end-of-line helpers that compensated are gone.

`reportedRange` clamps to the buffer, which is defence against a report that raced an edit rather than distrust of the script, and it never drops a diagnostic for being out of range: a line the buffer no longer has falls back to the whole of the first line (the columns and end from that line are equally stale, so they're discarded with it — clamping the end independently would span the whole file), columns past the end of a line that shrank clamp to it, and a range that comes out empty or inverted widens to the end of its line, since a zero-width range renders as a bare caret.

#### Conventions script (`scripts/qml-lint-conventions.py`)
`handler/qmlconventions.go` drives it two different ways. A workspace that ships the script is checked by it alone; every other workspace gets the built-in check (see **Built-in conventions check** below).

**Post-save fix (`conventionsRunner.Run`).** `DidSave` fires `<script> --fix` asynchronously after the lint run, with cwd=project root and no file argument — the real script walks every `*.qml` under its own root and rewrites each in place. We don't read its output: disk changes flow back to the editor through its own file watcher.

**Buffer check (`conventionsRunner.Check`).** Every diagnostic round runs `<script> --file - --json` and turns the report into warning-severity diagnostics under the `qml-conventions` source — every violation is a style nit, so there is no severity to map, unlike trs-check. We deliberately don't pass `--fix` here: with `--fix` the script reports against the source it rewrote, whose line numbers no longer match the buffer the editor is showing. The unfixed report therefore lists violations the post-save `--fix` will clear anyway; correct positions are worth that.

Both paths are strictly best-effort — missing script is a silent no-op, and a failing, silent, or non-JSON subprocess yields no diagnostics rather than an error. A broken convention tool must never block a save or lose another producer's diagnostics.

#### Built-in conventions check (`handler/conventions.go`)
The same rules as the script — `leading-blank-line` (the script only fixes this one, without reporting it), `file-structure`, `import-order`, `section-order`, `missing-section-separator`, `blank-after-open-brace`, `blank-before-close-brace` — computed from the tree-sitter tree instead of line regexes, and published under the same `qml-conventions` source. `diagProducers` picks it whenever no workspace root ships the script; the two never run together, since they would report the same line twice.

- **Own parse.** `conventionViolations` parses the buffer it is given with `QMLParser.ParseDetached` rather than reading the cached tree — for the producer and for `CodeAction` alike. `DidChange` stores the text before it reparses, so the cached tree can belong to a different buffer, and its rows and bytes would index past the end of a shorter one.
- **Classification is by node type.** `checkObject` walks the children of each `ui_object_initializer` and `memberSection` maps them onto sections; `ui_required` (`required foo`) is deliberately unclassified, matching the script.
- **Syntax errors.** An object whose subtree `HasError()` is skipped, and so is the header when a top-level `ERROR` exists — tree-sitter's recovery makes member lists unreliable, the same reason `collectDiagnostics` is a no-op. Silence beats a cascade.
- **Comments.** The grammar folds a comment following a statement into that statement's node, so use `endRow` (which ignores trailing comments), never `EndPoint().Row`, when measuring the gap to the next member.
- **Import order.** By group, then less nested first, then alphabetical — the script's `--fix` order. `QtQuick` then `Qt*` lead by default (`defaultImportOrder`); a configured order replaces that outright. `importOrder` in the nearest `.qmlconventions.ini` (searched upward from the file, re-read every round) lists module patterns to group by. Not `.qmlls.ini`: Quickshell generates that file as a symlink into its runtime dir. Path imports (`import "dir"`) take no part in ordering.
- **Fixes.** Violations carry an optional `TextEdit`; `conventionActions` turns them into quick fixes, `source.organizeImports` (the header rewrite, shared by every header violation) and `source.fixAll`. `section-order` has no fix, and the header rewrite is withheld when the import block contains a comment. Inserted text uses the buffer's line ending (`eol`), so a CRLF file stays CRLF. When the script is in charge `fixableViolations` (shared by `CodeAction` and `Formatting`) keeps only the two brace fixes: the script reports those rules but its `--fix` leaves them alone, and everything else it rewrites on save by its own rules.

#### Translation checker (`scripts/trs-check.py`)
`handler/trscheck.go` catches translation bugs xgettext can't — a helper called with the wrong arity, a source string xgettext cannot extract, placeholders that skip a number, QML using `Tr` without importing `Caelestia.I18n`. Check-only: the script has no `--fix`, so there is no post-save counterpart. Every diagnostic round runs `<script> --file - --stdin-name <path> --json` under the `trs-check` source. `--stdin-name` matters — the script labels its issues with that path, uses the extension to tell QML from C++, and skips the files implementing the helpers themselves; without it the buffer is checked as an unnamed QML file. Its report carries a `level` per issue, mapped onto error (breaks the string for translators) and warning (merely suspicious) severity, plus the usual range (see **Positions** above); the script itself also checks `*.cpp`/`*.hpp`, which we never send it since we only serve QML buffers.

## Notes for editing

- When adding a new LSP method, update both `Handler.Initialize`'s capabilities and add the method on `Handler`.
- The parser can return `nil` if grammar loading fails; all handler features guard against `h.parser == nil` and `tree == nil`.
- Incremental parse relies on calling `Parse` with the full new document text on every `DidChange`; the server does not apply individual content change ranges.
