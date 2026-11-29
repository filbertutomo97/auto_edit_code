// claude_edit.go
//
// Applies code edits described in a response.md file to your local source
// files. No API key and no network access are needed: you chat with Claude as
// usual, save its answer as response.md, and run this tool.
//
// WORKFLOW
//  1. Run:  go run claude_edit.go -format
//     and paste the printed instructions into the chat together with your
//     code and your request. Claude will answer in a machine-readable format.
//  2. Save Claude's answer as response.md (download the file if Claude made
//     one, or copy the text into a new response.md).
//  3. Apply it:
//     go run claude_edit.go -dir "D:\Project\GO\My Project" -response response.md
//     The tool shows a diff, asks for confirmation, backs up the original to
//     <file>.bak, and writes the update.
//
// RESPONSE FORMAT (what the tool understands)
//
//	### FILE: main.go
//	<<<<<<< SEARCH
//	exact existing lines to replace
//	=======
//	new lines
//	>>>>>>> REPLACE
//
//	- Several SEARCH/REPLACE blocks per file are allowed, applied in order.
//	- Empty SEARCH = append the new lines to the end of the file.
//	- Replace or create a whole file:
//	    <<<<<<< WHOLE_FILE
//	    full file content
//	    >>>>>>> END
//	- Any text outside the blocks (explanations, markdown fences) is ignored.
//
// FLAGS (before any other arguments)
//
//	-response  path to the response file (default "response.md")
//	-dir       project folder that the "### FILE:" paths are relative to (default ".")
//	-file      apply the response to THIS file instead of the name written in the
//	           response. Absolute path, or relative to -dir. The "### FILE:" line
//	           may then be left out. Only valid when the response targets one file.
//	-yes       apply without asking
//	-dry-run   show diffs only, write nothing
//	-format    print the instructions to paste into the chat, then exit
package main

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const formatInstructions = `Reply in the "response.md" edit format so a local tool can apply it automatically.

Rules:
- For each file to change, start with a line:  ### FILE: relative/path/to/file.go
- Then one or more edit blocks:
<<<<<<< SEARCH
exact existing lines to replace (copy them exactly from my file; include enough lines to be unique)
=======
the new lines
>>>>>>> REPLACE
- To add new code at the end of a file, leave the SEARCH part empty.
- To replace or create a whole file, use:
<<<<<<< WHOLE_FILE
full file content
>>>>>>> END
- Do not put markdown code fences inside the blocks. Put explanations outside the blocks.
- Provide the answer as a downloadable file named response.md.`

type opKind int

const (
	opSearchReplace opKind = iota
	opWholeFile
)

type edit struct {
	kind    opKind
	search  string
	replace string
	line    int // line number in response.md where the block starts
}

type fileEdits struct {
	path     string
	edits    []edit
	explicit bool // path was given with -file rather than taken from the response
}

var stdin = bufio.NewReader(os.Stdin)

// ---------- main ----------

func main() {
	respPath := flag.String("response", "response.md", "path to the response file saved from Claude")
	dir := flag.String("dir", ".", "project folder that file paths in the response are relative to")
	file := flag.String("file", "", "apply the response to this file (absolute, or relative to -dir) instead of the name in the response")
	yes := flag.Bool("yes", false, "apply changes without asking for confirmation")
	dry := flag.Bool("dry-run", false, "show diffs but do not write any files")
	format := flag.Bool("format", false, "print the instructions to paste into the chat, then exit")
	flag.Parse()

	if *format {
		fmt.Println(formatInstructions)
		return
	}

	raw, err := os.ReadFile(*respPath)
	if err != nil {
		fatal(fmt.Errorf("read response file: %w", err))
	}
	files, err := parseResponse(string(raw), *file != "")
	if err != nil {
		fatal(err)
	}

	if *file != "" {
		if len(files) != 1 {
			fatal(fmt.Errorf("-file can only be used when the response targets one file, but it contains %d; remove -file or split the response", len(files)))
		}
		files[0].path = *file
		files[0].explicit = true
	}

	failed := 0
	for _, fe := range files {
		if err := processFile(*dir, fe, *yes, *dry); err != nil {
			fmt.Fprintf(os.Stderr, "✗ %s: %v\n", fe.path, err)
			failed++
		}
	}
	if failed > 0 {
		os.Exit(1)
	}
}

// ---------- parsing ----------

func parseResponse(data string, allowHeaderless bool) ([]*fileEdits, error) {
	lines := strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n")

	var files []*fileEdits
	byPath := map[string]*fileEdits{}
	var cur *fileEdits

	const (
		outside = iota
		inSearch
		inReplace
		inWhole
	)
	state := outside
	var search, replace []string
	start := 0

	for i, raw := range lines {
		n := i + 1
		line := strings.TrimRight(raw, " \t\r")

		switch state {
		case outside:
			trim := strings.TrimSpace(raw)
			switch {
			case strings.HasPrefix(trim, "### FILE:"):
				p := strings.Trim(strings.TrimSpace(strings.TrimPrefix(trim, "### FILE:")), "`\"'")
				if p == "" {
					return nil, fmt.Errorf("response line %d: empty file name after \"### FILE:\"", n)
				}
				if fe, ok := byPath[p]; ok {
					cur = fe
				} else {
					cur = &fileEdits{path: p}
					byPath[p] = cur
					files = append(files, cur)
				}
			case line == "<<<<<<< SEARCH", line == "<<<<<<< WHOLE_FILE":
				if cur == nil {
					if !allowHeaderless {
						return nil, fmt.Errorf("response line %d: edit block found before any \"### FILE:\" line (or name the target with -file)", n)
					}
					// No "### FILE:" line: the target is supplied by -file.
					cur = &fileEdits{}
					files = append(files, cur)
				}
				start = n
				search, replace = nil, nil
				if line == "<<<<<<< SEARCH" {
					state = inSearch
				} else {
					state = inWhole
				}
			}

		case inSearch:
			if line == "=======" {
				state = inReplace
			} else {
				search = append(search, raw)
			}

		case inReplace:
			if line == ">>>>>>> REPLACE" {
				cur.edits = append(cur.edits, edit{
					kind:    opSearchReplace,
					search:  strings.Trim(strings.Join(search, "\n"), "\n"),
					replace: strings.Trim(strings.Join(replace, "\n"), "\n"),
					line:    start,
				})
				state = outside
			} else {
				replace = append(replace, raw)
			}

		case inWhole:
			if line == ">>>>>>> END" {
				cur.edits = append(cur.edits, edit{
					kind:    opWholeFile,
					replace: strings.Join(replace, "\n") + "\n",
					line:    start,
				})
				state = outside
			} else {
				replace = append(replace, raw)
			}
		}
	}

	if state != outside {
		return nil, fmt.Errorf("response line %d: edit block was never closed", start)
	}

	var withEdits []*fileEdits
	for _, fe := range files {
		if len(fe.edits) > 0 {
			withEdits = append(withEdits, fe)
		}
	}
	if len(withEdits) == 0 {
		return nil, errors.New("no edit blocks found in the response file (run with -format to see the expected format)")
	}
	return withEdits, nil
}

// ---------- applying edits ----------

func processFile(dir string, fe *fileEdits, autoYes, dry bool) error {
	full, err := resolveTarget(dir, fe)
	if err != nil {
		return err
	}

	var origBytes []byte
	exists := true
	mode := os.FileMode(0o644)
	if b, rerr := os.ReadFile(full); rerr == nil {
		origBytes = b
		if st, serr := os.Stat(full); serr == nil {
			mode = st.Mode().Perm()
		}
	} else if errors.Is(rerr, os.ErrNotExist) {
		exists = false
	} else {
		return fmt.Errorf("read file: %w", rerr)
	}

	// Work with \n internally, restore Windows line endings when writing.
	crlf := bytes.Contains(origBytes, []byte("\r\n"))
	orig := strings.ReplaceAll(string(origBytes), "\r\n", "\n")

	updated, err := applyEdits(orig, exists, fe.edits)
	if err != nil {
		return fmt.Errorf("%w (nothing was changed in this file)", err)
	}
	if exists && updated == orig {
		fmt.Printf("✓ %s: no changes needed\n", fe.path)
		return nil
	}

	tag := ""
	if !exists {
		tag = "(new file) "
	}
	fmt.Printf("\n=== %s %s===\n", fe.path, tag)
	printDiff(orig, updated)
	fmt.Println()

	if dry {
		fmt.Println("(dry-run) nothing written.")
		return nil
	}
	if !autoYes && !confirm(fmt.Sprintf("Apply changes to %s?", fe.path)) {
		fmt.Println("Skipped.")
		return nil
	}

	out := updated
	if crlf {
		out = strings.ReplaceAll(updated, "\n", "\r\n")
	}

	if exists {
		if err := os.WriteFile(full+".bak", origBytes, mode); err != nil {
			return fmt.Errorf("write backup: %w", err)
		}
	} else if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return fmt.Errorf("create folder: %w", err)
	}
	if err := os.WriteFile(full, []byte(out), mode); err != nil {
		return fmt.Errorf("write file: %w", err)
	}

	if exists {
		fmt.Printf("✓ Updated %s (backup: %s.bak)\n", full, full)
	} else {
		fmt.Printf("✓ Created %s\n", full)
	}
	return nil
}

func applyEdits(content string, exists bool, edits []edit) (string, error) {
	for _, e := range edits {
		switch e.kind {
		case opWholeFile:
			content = e.replace

		case opSearchReplace:
			if strings.TrimSpace(e.search) == "" {
				// Empty SEARCH: append to the end of the file.
				if content != "" {
					if !strings.HasSuffix(content, "\n") {
						content += "\n"
					}
					content += "\n"
				}
				content += e.replace + "\n"
				continue
			}
			if !exists {
				return "", fmt.Errorf("response line %d: the file does not exist, so a SEARCH/REPLACE block cannot be applied", e.line)
			}
			next, err := replaceOnce(content, e.search, e.replace)
			if err != nil {
				return "", fmt.Errorf("response line %d: %w", e.line, err)
			}
			content = next
		}
	}
	return content, nil
}

// replaceOnce replaces the single occurrence of search in content. If there is
// no exact match it retries ignoring trailing whitespace on each line.
func replaceOnce(content, search, replace string) (string, error) {
	count := strings.Count(content, search)
	if count == 1 {
		return strings.Replace(content, search, replace, 1), nil
	}
	if count > 1 {
		return "", fmt.Errorf("SEARCH text matches %d places; it must be unique", count)
	}

	norm := func(s string) string { return strings.TrimRight(s, " \t\r") }
	cl := strings.Split(content, "\n")
	sl := strings.Split(search, "\n")

	var hits []int
	for i := 0; i+len(sl) <= len(cl); i++ {
		ok := true
		for j := range sl {
			if norm(cl[i+j]) != norm(sl[j]) {
				ok = false
				break
			}
		}
		if ok {
			hits = append(hits, i)
		}
	}
	if len(hits) == 0 {
		return "", errors.New("SEARCH text not found in the file (has the file changed since you sent it to Claude?)")
	}
	if len(hits) > 1 {
		return "", fmt.Errorf("SEARCH text matches %d places; it must be unique", len(hits))
	}

	h := hits[0]
	out := append([]string{}, cl[:h]...)
	if replace != "" {
		out = append(out, strings.Split(replace, "\n")...)
	}
	out = append(out, cl[h+len(sl):]...)
	return strings.Join(out, "\n"), nil
}

// resolveTarget returns the file to edit. A path typed by the user with -file
// may be absolute or relative to dir. A path that came from the response file
// is restricted to the project folder (see resolvePath).
func resolveTarget(dir string, fe *fileEdits) (string, error) {
	if fe.explicit {
		p := filepath.FromSlash(strings.TrimSpace(fe.path))
		if filepath.IsAbs(p) {
			return filepath.Clean(p), nil
		}
		return filepath.Join(dir, p), nil
	}
	return resolvePath(dir, fe.path)
}

// resolvePath joins dir and rel, refusing absolute paths and paths that
// escape the project folder.
func resolvePath(dir, rel string) (string, error) {
	rel = filepath.FromSlash(strings.TrimSpace(rel))
	if filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" {
		return "", errors.New("absolute paths are not allowed in the response file")
	}
	clean := filepath.Clean(rel)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("path escapes the project folder")
	}
	return filepath.Join(dir, clean), nil
}

// ---------- diff ----------

type dline struct {
	op   rune // ' ', '-', '+'
	text string
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	l := strings.Split(s, "\n")
	if l[len(l)-1] == "" {
		l = l[:len(l)-1]
	}
	return l
}

// diffLines computes a line diff using the longest common subsequence on the
// part of the files between the common prefix and common suffix.
func diffLines(a, b []string) ([]dline, bool) {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	am, bm := a[pre:len(a)-suf], b[pre:len(b)-suf]
	n, m := len(am), len(bm)
	if n*m > 4000000 {
		return nil, false
	}

	t := make([]int32, (n+1)*(m+1))
	idx := func(i, j int) int { return i*(m+1) + j }
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			switch {
			case am[i] == bm[j]:
				t[idx(i, j)] = t[idx(i+1, j+1)] + 1
			case t[idx(i+1, j)] >= t[idx(i, j+1)]:
				t[idx(i, j)] = t[idx(i+1, j)]
			default:
				t[idx(i, j)] = t[idx(i, j+1)]
			}
		}
	}

	var out []dline
	for _, l := range a[:pre] {
		out = append(out, dline{' ', l})
	}
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case am[i] == bm[j]:
			out = append(out, dline{' ', am[i]})
			i++
			j++
		case t[idx(i+1, j)] >= t[idx(i, j+1)]:
			out = append(out, dline{'-', am[i]})
			i++
		default:
			out = append(out, dline{'+', bm[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, dline{'-', am[i]})
	}
	for ; j < m; j++ {
		out = append(out, dline{'+', bm[j]})
	}
	for _, l := range a[len(a)-suf:] {
		out = append(out, dline{' ', l})
	}
	return out, true
}

func printDiff(oldText, newText string) {
	a, b := splitLines(oldText), splitLines(newText)
	d, ok := diffLines(a, b)
	if !ok {
		fmt.Printf("(file too large to diff) %d lines -> %d lines\n", len(a), len(b))
		return
	}

	const ctx = 2
	show := make([]bool, len(d))
	for i, l := range d {
		if l.op == ' ' {
			continue
		}
		lo, hi := i-ctx, i+ctx
		if lo < 0 {
			lo = 0
		}
		if hi > len(d)-1 {
			hi = len(d) - 1
		}
		for k := lo; k <= hi; k++ {
			show[k] = true
		}
	}

	skipped := false
	for i, l := range d {
		if !show[i] {
			if !skipped {
				fmt.Println("   ...")
				skipped = true
			}
			continue
		}
		skipped = false
		fmt.Printf("%c %s\n", l.op, l.text)
	}
}

// ---------- helpers ----------

func confirm(q string) bool {
	fmt.Printf("%s [y/N]: ", q)
	ans, _ := stdin.ReadString('\n')
	ans = strings.ToLower(strings.TrimSpace(ans))
	return ans == "y" || ans == "yes"
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
