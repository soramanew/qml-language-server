# lexim

A Go-based Language Server for QML (Qt Meta-Object Language) that provides intelligent code editing features.

This is a fork of [cushycush/qml-language-server](https://github.com/cushycush/qml-language-server).

> [!NOTE]
> This is entirely vibe coded.
> It was built because `qmlls` sucks, and I needed something better (yes, I consider an entirely vibe coded
> LSP is better than `qmlls`).
> This also has custom integration with the Caelestia codebase (the custom lint scripts from it).

## Installation

### Build from Source

Requires Go 1.26.1+.

```bash
git clone https://github.com/soramanew/lexim.git
cd lexim
make build
```

`make install` will build the binary and copy it to `~/.local/bin`.

## Editor Configuration

### VS Code

1. Install the "Local LSP" extension or create a custom extension
2. Add to your settings.json:

```json
{
  "languageServers": {
    "qml": {
      "command": "lexim",
      "filetypes": ["qml"]
    }
  }
}
```

### Neovim

For Neovim 0.11+, use the built-in LSP configuration:

```lua
vim.lsp.config.qml = {
  name = "lexim",
  filetypes = { "qml" },
  root_dir = function(fname)
    local root_patterns = { '.git', '.qml', 'qmldir' }
    for _, pattern in ipairs(root_patterns) do
      local root = vim.fs.find(pattern, { path = fname, upward = true })[1]
      if root then
        return vim.fs.dirname(root)
      end
    end
    return vim.fs.dirname(fname)
  end,
  cmd = { "lexim" },
}

vim.lsp.enable("qml")
```

For Neovim 0.10 and earlier, use `lspconfig`:

```lua
local lspconfig = require('lspconfig')

lspconfig.qmlls.setup {
  cmd = { "lexim" },
  filetypes = { "qml" },
  root_dir = function(fname)
    return lspconfig.util.find_git_roots(fname) or lspconfig.util.find_root({ '*.qml' }, fname)
  end,
}
```

### Neovim with blink.cmp

For a modern completion experience with fuzzy matching and snippets, use [blink.cmp](https://github.com/saghen/blink.cmp):

```lua
{
  'saghen/blink.cmp',
  opts = {
    sources = {
      default = { 'lsp' },
    },
    completion = {
      documentation = {
        auto_show = true,
      },
    },
  },
}
```

## Coding Conventions

Every QML file is checked against the
[Qt QML coding conventions](https://doc.qt.io/qt-6/qml-codingconventions.html)
and violations show up as `qml-conventions` warnings:

| Rule                        | Checks                                        |
| --------------------------- | --------------------------------------------- |
| `leading-blank-line`        | No blank lines at the start of the file       |
| `file-structure`            | Pragmas, blank line, imports, blank line      |
| `import-order`              | Module imports in order                       |
| `section-order`             | id, properties, signals, functions, bindings, |
|                             | child objects, inline components              |
| `missing-section-separator` | Blank line where the section changes          |
| `blank-after-open-brace`    | No blank line right after `{`                 |
| `blank-before-close-brace`  | No blank line right before `}`                |

Everything except `section-order` has a quick fix, and formatting the
document applies them all, except for the import block (`file-structure` and
`import-order`). That one is offered as `source.organizeImports`. All fixes
together are also available as `source.fixAll`.

Imports are expected with `QtQuick` modules first, other `Qt*` modules
next, then everything else. Within each of those, less nested modules come
first (`Quickshell` before `Caelestia.Config`), then alphabetical order (byte
order, so capitalised modules come first). Path imports such as `import "widgets"` are left where
they are. To use another order, put a `.qmlconventions.ini` in the project
root (it is looked up from the file's directory upward):

```ini
importOrder=QtQuick,Qt*,Quickshell,qs.config,qs
```

Imports are grouped in the listed order and sorted the same way within a
group. An entry matches a module and its submodules (`QtQuick` covers
`QtQuick.Controls`), or any module with that prefix when it ends in `*`. The
longest match wins, unlisted modules go last, and a bare `*` entry places
them elsewhere. The list replaces the default order entirely, so `QtQuick`
and `Qt*` lead only if it says so.

A project that ships `scripts/qml-lint-conventions.py` is checked by that
script instead. The two brace rules keep their quick fix there, since the
script reports them but cannot fix them.

## Command Line and CI

`lexim check [options] [paths...]` runs the same checks as the editor (qmllint, the
conventions check and the project's translation script) over every `*.qml`
file under the given paths, or the working directory when none are given.
Inside a git repository, files git ignores (a `build/` directory, say) are
left out, unless named explicitly. Hidden directories are always skipped.

```bash
lexim check            # the whole project
lexim check ui Main.qml
lexim check --qmlls-ini build/.qmlls.ini --bare ui
```

Use `--qmlls-ini FILE` to supply one generated configuration for all files.
Relative paths in `buildDir` and `importPaths` resolve from the directory
containing the configuration. Lexim discovers it per source file by default.

`--bare` (or `-b`) disables qmllint's default import directories so an installed
module cannot take precedence over a local build. Include the Qt QML
directory in `importPaths` after the project's modules when using this flag.

Findings are printed one per line (wrapped here):

```
ui/Bar.qml:4:1: warning: no blank line expected after opening brace
  [qml-conventions/blank-after-open-brace]
```

| Exit status | Meaning                                     |
| ----------- | ------------------------------------------- |
| 0           | No findings                                 |
| 1           | At least one finding, of any severity       |
| 2           | The check could not run (no qmllint, etc.)  |

The project's `scripts/` are looked up in the working directory, then in
each directory given. Finding no QML files at all is an error.
`qmllint` is required: if it is missing, or crashes on a file, the check
exits with status 2 rather than passing unchecked.

`lexim version` prints the version and `lexim help` lists the commands. With
no command, `lexim` runs the language server; an unknown command prints the
help and exits with status 1.

## Development

```bash
make test       # run tests with race detector
make lint       # golangci-lint
make coverage   # generate coverage report
make build      # compile binary
```

### Project Dependencies

- [go-lsp](https://github.com/owenrumney/go-lsp) - LSP protocol implementation
- [gotreesitter](https://github.com/odvcencio/gotreesitter) - Pure-Go tree-sitter runtime

## License

MIT License - See LICENSE file for details

## Contributing

Contributions welcome! Please open an issue or submit a pull request.

## Acknowledgments

- [gotreesitter](https://github.com/odvcencio/gotreesitter) - Pure-Go tree-sitter runtime
- [tree-sitter-qmljs](https://github.com/yuja/tree-sitter-qmljs) - QML grammar for tree-sitter
- [go-lsp](https://github.com/owenrumney/go-lsp) - Go LSP library
