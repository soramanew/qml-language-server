package handler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/owenrumney/go-lsp/lsp"
)

// Check runs every diagnostic producer over the *.qml files under paths, the
// batch counterpart of the rounds startDiagnostics runs per open document.
// The project scripts are looked up under root, then under each directory
// in paths.
// Findings go to out as `path:line:col: severity: message [source/rule]`;
// the count is returned so the caller can pick an exit status. A missing
// qmllint is an error: skipping it would let a run pass unchecked.
func (h *Handler) Check(ctx context.Context, root string, paths []string, out io.Writer) (int, error) {
	if h.qmllint == nil {
		return 0, errors.New("qmllint not found")
	}
	files, dirs, err := qmlFiles(ctx, paths)
	if err != nil {
		return 0, err
	}
	if len(files) == 0 {
		return 0, errors.New("no QML files to check")
	}
	roots := append([]string{root}, dirs...)
	h.workspace.setRoots(roots)
	h.conventions.SetRoots(roots)
	h.trscheck.SetRoots(roots)

	results := make([][]lsp.Diagnostic, len(files))
	errs := make([]error, len(files))
	slots := make(chan struct{}, runtime.NumCPU())
	var wg sync.WaitGroup
	for i, file := range files {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			results[i], errs[i] = h.checkFile(ctx, file)
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return 0, err
	}

	findings := 0
	for i, file := range files {
		for _, d := range results[i] {
			_, _ = fmt.Fprintf(out, "%s:%d:%d: %s: %s [%s]\n", file, d.Range.Start.Line+1,
				d.Range.Start.Character+1, severityName(d.Severity), d.Message, diagnosticLabel(d))
		}
		findings += len(results[i])
	}
	return findings, nil
}

// qmlFiles expands paths into the QML files to check. A file named
// explicitly is taken as it is. A directory contributes what git would track
// in it, so ignored build output stays out; outside a repository it is
// walked instead. Hidden entries are skipped either way. The directories
// among paths are returned alongside.
func qmlFiles(ctx context.Context, paths []string) (files, dirs []string, err error) {
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, nil, err
		}
		if !info.IsDir() {
			files = append(files, p)
			continue
		}
		dirs = append(dirs, p)
		found, err := gitQMLFiles(ctx, p)
		if err != nil {
			found, err = walkQMLFiles(p)
		}
		if err != nil {
			return nil, nil, err
		}
		files = append(files, found...)
	}
	return files, dirs, nil
}

// gitQMLFiles lists the tracked and untracked-but-not-ignored QML files
// under dir. It fails when dir is not in a repository or git is missing.
func gitQMLFiles(ctx context.Context, dir string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "git", "ls-files", "-z", "--cached", "--others",
		"--exclude-standard", "--deduplicate", "--", "*.qml")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var files []string
	for rel := range strings.SplitSeq(string(out), "\x00") {
		if rel == "" || hiddenPath(rel) {
			continue
		}
		file := filepath.Join(dir, rel)
		// The index still lists a file deleted from the working tree.
		if _, err := os.Stat(file); err != nil {
			continue
		}
		files = append(files, file)
	}
	return files, nil
}

func hiddenPath(rel string) bool {
	for part := range strings.SplitSeq(rel, "/") {
		if strings.HasPrefix(part, ".") {
			return true
		}
	}
	return false
}

func walkQMLFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != dir && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".qml") {
			files = append(files, path)
		}
		return nil
	})
	return files, err
}

// checkFile runs the producers over one file and returns their findings in
// position order. A producer that fails or runs out of time is an error
// rather than an empty result, which would read as a pass.
func (h *Handler) checkFile(ctx context.Context, file string) ([]lsp.Diagnostic, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	producers := h.diagProducers(pathToURI(abs), abs, string(content))
	results := make([][]lsp.Diagnostic, len(producers))
	errs := make([]error, len(producers))
	var wg sync.WaitGroup
	for i, p := range producers {
		wg.Go(func() {
			checkCtx, cancel := context.WithTimeout(ctx, p.timeout)
			defer cancel()
			diags, err := p.check(checkCtx)
			if err == nil {
				err = checkCtx.Err()
			}
			if err != nil {
				errs[i] = fmt.Errorf("%s: %s: %w", file, p.source, err)
			}
			results[i] = diags
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	diags := slices.Concat(results...)
	slices.SortStableFunc(diags, func(a, b lsp.Diagnostic) int {
		return cmp.Or(a.Range.Start.Line-b.Range.Start.Line, a.Range.Start.Character-b.Range.Start.Character)
	})
	return diags, nil
}

func severityName(severity *lsp.DiagnosticSeverity) string {
	if severity == nil {
		return "warning"
	}
	switch *severity {
	case lsp.SeverityError:
		return "error"
	case lsp.SeverityInformation:
		return "info"
	case lsp.SeverityHint:
		return "hint"
	default:
		return "warning"
	}
}

func diagnosticLabel(d lsp.Diagnostic) string {
	code := strings.Trim(string(d.Code), `"`)
	if code == "" {
		return d.Source
	}
	return d.Source + "/" + code
}
