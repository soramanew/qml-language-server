package handler

import (
	"context"

	"github.com/owenrumney/go-lsp/lsp"
)

// Formatting runs Qt's qmlformat, then applies the conventions fixes to its
// output. qmlformat stays the source of truth for layout — its output matches
// the command line exactly — and the conventions fixes only add or remove
// blank lines. Without qmlformat, or when it fails, they apply to the buffer
// as it is.
func (h *Handler) Formatting(ctx context.Context, params *lsp.DocumentFormattingParams) ([]lsp.TextEdit, error) {
	uri := params.TextDocument.URI
	doc, ok := h.getDocument(uri)
	if !ok {
		return nil, nil
	}
	formatted := doc
	if out, err := h.qmlformat.Format(ctx, doc); err == nil && out != "" {
		formatted = out
	}
	formatted = h.formatConventions(uriToPath(uri), formatted)
	if formatted == doc {
		return []lsp.TextEdit{}, nil
	}
	return []lsp.TextEdit{{
		Range:   wholeDocumentRange(doc),
		NewText: formatted,
	}}, nil
}

// RangeFormatting isn't something qmlformat supports directly. We format
// the whole document and hand back the single replacement — Qt's
// qmlformat doesn't know how to operate on a partial range, and trying
// to stitch one together from qmlformat'd fragments would almost
// certainly desync the indent level.
func (h *Handler) RangeFormatting(ctx context.Context, params *lsp.DocumentRangeFormattingParams) ([]lsp.TextEdit, error) {
	return h.Formatting(ctx, &lsp.DocumentFormattingParams{
		TextDocument: params.TextDocument,
		Options:      params.Options,
	})
}

// wholeDocumentRange returns a range covering every character in doc.
// The end position is at the end of the last line (not beyond it), which
// every LSP client we've seen accepts without issue.
func wholeDocumentRange(doc string) lsp.Range {
	lastLine := 0
	lastLineLen := 0
	for i := 0; i < len(doc); i++ {
		if doc[i] == '\n' {
			lastLine++
			lastLineLen = 0
		} else {
			lastLineLen++
		}
	}
	return lsp.Range{
		Start: lsp.Position{Line: 0, Character: 0},
		End:   lsp.Position{Line: lastLine, Character: lastLineLen},
	}
}
