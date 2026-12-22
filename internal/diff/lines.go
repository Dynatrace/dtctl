package diff

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// maxEdits bounds the work Lines spends on finding the smallest diff: two
// texts that differ in more lines than this are diffed coarsely, the changed
// region shown as removed and then added, which is still a correct diff.
const maxEdits = 1000

// Lines returns a unified diff of oldText and newText by line: a "--- oldLabel"
// and "+++ newLabel" header, then the changed lines in "@@" hunks with up to
// context unchanged lines around them. It returns "" when the texts are the
// same line by line, which includes texts that differ only in a trailing
// newline.
func Lines(oldText, newText, oldLabel, newLabel string, context int) string {
	a, b := splitLines(oldText), splitLines(newText)
	ops := editScript(a, b)
	hunks := hunksOf(ops, context)
	if len(hunks) == 0 {
		return ""
	}
	var out strings.Builder
	fmt.Fprintf(&out, "--- %s\n+++ %s\n", oldLabel, newLabel)
	for _, h := range hunks {
		writeHunk(&out, ops[h.start:h.end], a, b)
	}
	return out.String()
}

// Trim cuts a diff to its first maxLines lines and each line to maxWidth
// characters, so it fits in an error message. A cut diff ends in a line that
// says how many lines are not shown. maxLines or maxWidth of 0 or less leave
// that dimension uncut.
//
// The file header, the --- and +++ lines before the first hunk, keeps its
// width: it names the two sides, such as the file an unsaved edit is kept in,
// and a name cut short names nothing.
func Trim(diff string, maxLines, maxWidth int) string {
	lines := splitLines(diff)
	cut := 0
	if maxLines > 0 && len(lines) > maxLines {
		cut = len(lines) - maxLines
		lines = lines[:maxLines]
	}
	var out strings.Builder
	header := true
	for _, l := range lines {
		header = header && (strings.HasPrefix(l, "--- ") || strings.HasPrefix(l, "+++ "))
		if !header && maxWidth > 0 && utf8.RuneCountInString(l) > maxWidth {
			l = string([]rune(l)[:maxWidth-1]) + "…"
		}
		out.WriteString(l)
		out.WriteByte('\n')
	}
	if cut > 0 {
		fmt.Fprintf(&out, "… %d more %s not shown\n", cut, plural(cut, "line", "lines"))
	}
	return out.String()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// splitLines splits text into its lines, without their line endings.
func splitLines(text string) []string {
	text = strings.TrimSuffix(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

type opKind int

const (
	opEqual opKind = iota
	opDelete
	opInsert
)

// op is one step of an edit script. a and b are the number of lines of the old
// and the new text before the step: for an equal or a deleted line, a is its
// index in the old text; for an equal or an inserted line, b is its index in
// the new text.
type op struct {
	kind opKind
	a, b int
}

// editScript returns the steps that turn a into b, deletions before insertions
// within each change.
func editScript(a, b []string) []op {
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}

	ops := make([]op, 0, max(len(a), len(b)))
	for i := 0; i < prefix; i++ {
		ops = append(ops, op{opEqual, i, i})
	}
	ops = append(ops, middle(a[prefix:len(a)-suffix], b[prefix:len(b)-suffix], prefix, prefix)...)
	for i := suffix; i > 0; i-- {
		ops = append(ops, op{opEqual, len(a) - i, len(b) - i})
	}
	return ops
}

// middle returns the edit script of a and b, the parts of two texts between
// their common prefix and suffix, which start at line ao and bo of them.
//
// It is Myers' O(ND) algorithm ("An O(ND) Difference Algorithm and Its
// Variations", 1986): the smallest diff, with deletions before insertions.
// Past maxEdits changed lines it gives up on the smallest diff and deletes a
// whole, then inserts b whole.
func middle(a, b []string, ao, bo int) []op {
	n, m := len(a), len(b)
	if n == 0 || m == 0 {
		return replaceAll(n, m, ao, bo)
	}
	// The search takes at most n+m steps, and gives up after maxEdits.
	limit := maxEdits
	if n <= maxEdits && m <= maxEdits-n {
		limit = n + m
	}

	// v[k+off] is the furthest x reached on diagonal k = x - y, for k from
	// -(limit+1) to limit+1. trace[d] is v as it was before step d, from
	// diagonal -(d-1) to d-1: what the backtrack reads to find the step that
	// led to each point. v has the size the longest search needs.
	const off = maxEdits + 1
	v := make([]int, 2*maxEdits+3)
	var trace [][]int
	end := -1
	for d := 0; d <= limit && end < 0; d++ {
		if d == 0 {
			trace = append(trace, nil)
		} else {
			trace = append(trace, append([]int(nil), v[off-d+1:off+d]...))
		}
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1] // down: a line of b inserted
			} else {
				x = v[off+k-1] + 1 // right: a line of a deleted
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[off+k] = x
			if x >= n && y >= m {
				end = d
				break
			}
		}
	}
	if end < 0 {
		return replaceAll(n, m, ao, bo)
	}

	// Walk back from (n, m) to (0, 0), collecting the steps in reverse.
	rev := make([]op, 0, max(n, m))
	x, y := n, m
	for d := end; d >= 0; d-- {
		k := x - y
		if d == 0 {
			for x > 0 {
				x--
				y--
				rev = append(rev, op{opEqual, ao + x, bo + y})
			}
			break
		}
		prev := trace[d] // diagonals -(d-1)..d-1
		at := func(k int) int { return prev[k+d-1] }
		var pk int
		if k == -d || (k != d && at(k-1) < at(k+1)) {
			pk = k + 1
		} else {
			pk = k - 1
		}
		px := at(pk)
		py := px - pk
		for x > px && y > py {
			x--
			y--
			rev = append(rev, op{opEqual, ao + x, bo + y})
		}
		if pk == k+1 {
			y--
			rev = append(rev, op{opInsert, ao + x, bo + y})
		} else {
			x--
			rev = append(rev, op{opDelete, ao + x, bo + y})
		}
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return deletionsFirst(rev)
}

// deletionsFirst reorders each run of changes in ops to delete all its lines
// before it inserts any, as diffs are read: the old lines, then what replaces
// them.
func deletionsFirst(ops []op) []op {
	for i := 0; i < len(ops); {
		if ops[i].kind == opEqual {
			i++
			continue
		}
		j := i
		var dels, ins int
		for ; j < len(ops) && ops[j].kind != opEqual; j++ {
			if ops[j].kind == opDelete {
				dels++
			} else {
				ins++
			}
		}
		a, b := ops[i].a, ops[i].b
		for k := 0; k < dels; k++ {
			ops[i+k] = op{opDelete, a + k, b}
		}
		for k := 0; k < ins; k++ {
			ops[i+dels+k] = op{opInsert, a + dels, b + k}
		}
		i = j
	}
	return ops
}

// replaceAll is the edit script that deletes n lines and inserts m.
func replaceAll(n, m, ao, bo int) []op {
	ops := make([]op, 0, max(n, m))
	for i := 0; i < n; i++ {
		ops = append(ops, op{opDelete, ao + i, bo})
	}
	for j := 0; j < m; j++ {
		ops = append(ops, op{opInsert, ao + n, bo + j})
	}
	return ops
}

// hunk is ops[start:end], a run of changes with their context.
type hunk struct{ start, end int }

// hunksOf groups the changes in ops into hunks with up to context unchanged
// lines before and after each; changes at most 2*context lines apart share a
// hunk.
func hunksOf(ops []op, context int) []hunk {
	if context < 0 {
		context = 0
	}
	var hunks []hunk
	i := 0
	for i < len(ops) {
		for i < len(ops) && ops[i].kind == opEqual {
			i++
		}
		if i == len(ops) {
			break
		}
		start := i - context
		if start < 0 {
			start = 0
		}
		if n := len(hunks); n > 0 && start < hunks[n-1].end {
			start = hunks[n-1].end
		}
		end := i
		for {
			for end < len(ops) && ops[end].kind != opEqual {
				end++
			}
			next := end
			for next < len(ops) && ops[next].kind == opEqual {
				next++
			}
			if next < len(ops) && next-end <= 2*context {
				end = next
				continue
			}
			break
		}
		stop := end + context
		if stop > len(ops) {
			stop = len(ops)
		}
		hunks = append(hunks, hunk{start, stop})
		i = stop
	}
	return hunks
}

// writeHunk writes the "@@" header and the lines of one hunk.
func writeHunk(out *strings.Builder, ops []op, a, b []string) {
	oldCount, newCount := 0, 0
	for _, o := range ops {
		if o.kind != opInsert {
			oldCount++
		}
		if o.kind != opDelete {
			newCount++
		}
	}
	// A side with no lines in the hunk is numbered by the line before it.
	oldStart, newStart := ops[0].a, ops[0].b
	if oldCount > 0 {
		oldStart++
	}
	if newCount > 0 {
		newStart++
	}
	fmt.Fprintf(out, "@@ -%s +%s @@\n", hunkRange(oldStart, oldCount), hunkRange(newStart, newCount))
	for _, o := range ops {
		switch o.kind {
		case opEqual:
			out.WriteString(" " + a[o.a] + "\n")
		case opDelete:
			out.WriteString("-" + a[o.a] + "\n")
		case opInsert:
			out.WriteString("+" + b[o.b] + "\n")
		}
	}
}

func hunkRange(start, count int) string {
	if count == 1 {
		return fmt.Sprint(start)
	}
	return fmt.Sprintf("%d,%d", start, count)
}
