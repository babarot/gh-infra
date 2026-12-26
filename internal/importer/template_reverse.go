package importer

import (
	"slices"
	"strings"
	"unicode"

	"github.com/pmezard/go-difflib/difflib"

	"github.com/babarot/gh-infra/internal/fileset"
)

func prepareTemplateReverse(templateContent, repo string, vars map[string]string) (fileset.RenderedTemplate, bool) {
	trace, err := fileset.RenderTemplateWithTrace(templateContent, repo, vars)
	if err != nil {
		return fileset.RenderedTemplate{}, false
	}
	return trace, true
}

// reverseRenderedTemplate rebuilds template source from rendered remote content.
// A line GitHub has as rendered keeps its template source. Within the lines
// that changed, each placeholder line has to be found again, in one place
// only, and its placeholder source text is reinserted there; the remote text
// around it is preserved. It gives up rather than guess, since a placeholder
// in the wrong place looks right for this repository and is wrong for others.
func reverseRenderedTemplate(trace fileset.RenderedTemplate, remote string) (string, bool) {
	remoteLines := fileset.SplitLinesKeepNewline(remote)
	renderedLines := make([]string, len(trace.Lines))
	for i, line := range trace.Lines {
		renderedLines[i] = line.Rendered
	}
	var out strings.Builder
	for _, op := range difflib.NewMatcher(renderedLines, remoteLines).GetOpCodes() {
		if op.Tag == 'e' {
			for _, line := range trace.Lines[op.I1:op.I2] {
				out.WriteString(line.Source)
			}
			continue
		}
		block, ok := reverseBlock(trace.Lines[op.I1:op.I2], remoteLines[op.J1:op.J2])
		if !ok {
			return "", false
		}
		out.WriteString(block)
	}
	if movedPlaceholder(trace.Lines, out.String()) {
		return "", false
	}
	return out.String(), true
}

// movedPlaceholder reports whether source may have a placeholder in another
// line than lines have it. Lines with different sources that render to the
// same text cannot be told apart on GitHub, so source must have as many of
// them, in the same order.
func movedPlaceholder(lines []fileset.RenderedLine, source string) bool {
	ambiguous := map[string]bool{} // rendered text of a placeholder line
	for _, line := range lines {
		if line.HasPlaceholder {
			ambiguous[line.Rendered] = true
		}
	}
	alike := map[string]string{} // source line → the text it renders to
	for text := range ambiguous {
		alike[text] = text // a line without a placeholder
	}
	before := map[string][]string{}
	for _, line := range lines {
		if ambiguous[line.Rendered] {
			alike[line.Source] = line.Rendered
			before[line.Rendered] = append(before[line.Rendered], line.Source)
		}
	}
	after := map[string][]string{}
	for _, line := range fileset.SplitLinesKeepNewline(source) {
		if text, ok := alike[line]; ok {
			after[text] = append(after[text], line)
		}
	}
	for text, sources := range before {
		// All of them the same: some may be gone, or changed.
		uniform := !slices.ContainsFunc(append(slices.Clone(after[text]), sources...), func(s string) bool { return s != sources[0] })
		if !uniform && !slices.Equal(sources, after[text]) {
			return true
		}
	}
	return false
}

// reverseBlock rebuilds the source of template lines that GitHub has changed
// to remote.
func reverseBlock(lines []fileset.RenderedLine, remote []string) (string, bool) {
	onlyPlaceholders := !slices.ContainsFunc(lines, func(l fileset.RenderedLine) bool { return !l.HasPlaceholder })
	var out strings.Builder
	next := 0
	for i, line := range lines {
		if !line.HasPlaceholder {
			continue
		}
		at, source := -1, ""
		for j := next; j < len(remote); j++ {
			// A line with nothing but punctuation around the placeholder
			// matches any line with its value in it, so where it is among
			// other lines has to say that it is the same line.
			if !hasRigidLiteral(line) && !onlyPlaceholders && (len(lines) != len(remote) || i != j) {
				continue
			}
			found, matches := reconstructLineFromRemote(line, remote[j])
			if matches == 0 {
				continue
			}
			if at >= 0 || matches > 1 {
				return "", false
			}
			at, source = j, found
		}
		if at < 0 {
			return "", false
		}
		for ; next < at; next++ {
			out.WriteString(remote[next])
		}
		out.WriteString(source)
		next = at + 1
	}
	for ; next < len(remote); next++ {
		out.WriteString(remote[next])
	}
	return out.String(), true
}

func hasRigidLiteral(line fileset.RenderedLine) bool {
	return slices.ContainsFunc(line.Segments, func(s fileset.RenderedSegment) bool {
		return s.Kind == fileset.SegmentLiteral && !isFlexibleLiteral(s.RenderedText)
	})
}

// reconstructLineFromRemote returns the source of line as GitHub has it, and
// in how many places of remote its first placeholder could be.
func reconstructLineFromRemote(line fileset.RenderedLine, remote string) (string, int) {
	source, matches := "", 0
	for at := range len(remote) + 1 {
		if s, ok := reconstructLineAt(line, remote, at); ok {
			source = s
			matches++
		}
	}
	return source, matches
}

// reconstructLineAt is reconstructLineFromRemote with the first placeholder
// at offset first of remote.
func reconstructLineAt(line fileset.RenderedLine, remote string, first int) (string, bool) {
	firstPlaceholder, lastPlaceholder := placeholderBounds(line.Segments)
	if firstPlaceholder < 0 {
		return "", false
	}

	var out strings.Builder
	pos := 0

	for i, seg := range line.Segments {
		if i == firstPlaceholder {
			if first < pos {
				return "", false
			}
			out.WriteString(remote[pos:first])
			pos = first
		}
		if seg.Kind == fileset.SegmentLiteral && (seg.RenderedText == "" ||
			isFlexibleEdgeLiteral(i, firstPlaceholder, lastPlaceholder, seg.RenderedText)) {
			continue
		}
		if !strings.HasPrefix(remote[pos:], seg.RenderedText) {
			return "", false
		}
		out.WriteString(seg.SourceText)
		pos += len(seg.RenderedText)
	}

	if hasRigidTrailingLiteral(line.Segments, lastPlaceholder) && pos != len(remote) {
		return "", false
	}

	out.WriteString(remote[pos:])
	return out.String(), true
}

func placeholderBounds(segments []fileset.RenderedSegment) (int, int) {
	first := -1
	last := -1
	for i, seg := range segments {
		if seg.Kind != fileset.SegmentPlaceholder {
			continue
		}
		if first < 0 {
			first = i
		}
		last = i
	}
	return first, last
}

func isFlexibleEdgeLiteral(index, firstPlaceholder, lastPlaceholder int, literal string) bool {
	if index != firstPlaceholder-1 && index != lastPlaceholder+1 {
		return false
	}
	return isFlexibleLiteral(literal)
}

func hasRigidTrailingLiteral(segments []fileset.RenderedSegment, lastPlaceholder int) bool {
	idx := lastPlaceholder + 1
	if idx < 0 || idx >= len(segments) {
		return false
	}
	seg := segments[idx]
	return seg.Kind == fileset.SegmentLiteral && seg.RenderedText != "" && !isFlexibleLiteral(seg.RenderedText)
}

// isFlexibleLiteral allows punctuation-only edge literals to drift around a
// placeholder while still preserving the placeholder itself, e.g.
// "/<% .Repo.Name %>" -> "<% .Repo.Name %>*". Alphanumeric literals stay rigid.
func isFlexibleLiteral(s string) bool {
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' || unicode.IsSpace(r) {
			continue
		}
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return false
		}
	}
	return true
}
