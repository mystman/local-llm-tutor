// Package retrieval turns the corpus into chunks and, later, searches them.
//
// Chunking is plain text processing: no model is involved, and the same input
// always gives the same chunks.
package retrieval

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Chunk is one searchable piece of the corpus.
type Chunk struct {
	// ID is stable: the file and the section, for example
	// "reference/metrics.md#metrics-configuration". A section split into several
	// chunks gets "~2", "~3" and so on after the first one.
	ID string
	// File is the path relative to the book's source folder.
	File string
	// Heading is the heading of the section the chunk starts in, without the # marks.
	Heading string
	// Text is what is embedded and shown to the model.
	Text string
}

// Options set the chunk sizes, in words.
type Options struct {
	// MaxWords: a section longer than this is split at paragraph boundaries. A
	// single paragraph or code block longer than this stays whole.
	MaxWords int
	// MinWords: a section shorter than this is merged with the next one, so that
	// a heading with one line under it does not become a chunk of its own.
	MinWords int
}

// DefaultOptions are starting values, not tuned.
var DefaultOptions = Options{MaxWords: 300, MinWords: 40}

// LoadCorpus reads every file listed in the manifest (one path per line,
// relative to srcDir) and returns their chunks in manifest order.
func LoadCorpus(srcDir, manifest string, opt Options) ([]Chunk, error) {
	f, err := os.Open(manifest)
	if err != nil {
		return nil, fmt.Errorf("open manifest: %w", err)
	}
	defer f.Close()

	var chunks []Chunk
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		rel := strings.TrimSpace(sc.Text())
		if rel == "" || strings.HasPrefix(rel, "#") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(srcDir, filepath.FromSlash(rel)))
		if err != nil {
			return nil, fmt.Errorf("read corpus file %s: %w", rel, err)
		}
		chunks = append(chunks, Split(rel, string(b), opt)...)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	return chunks, nil
}

// Split cuts one Markdown file into chunks.
//
// Lines that are mdBook directives ({{#include ...}} and the like) are removed,
// because they are build instructions, not text. A code block that becomes empty
// that way is removed too. Headings inside code blocks are not headings.
func Split(file, content string, opt Options) []Chunk {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	lines := dropDirectives(strings.Split(content, "\n"))
	secs := mergeSmall(parseSections(lines), opt.MinWords)

	seen := map[string]int{}
	var chunks []Chunk
	for _, s := range secs {
		bs := contentBlocks(s.lines)
		if len(bs) == 0 {
			continue
		}
		base := sectionID(file, s.heading, seen)
		for i, text := range pack(bs, opt.MaxWords) {
			id := base
			if i > 0 {
				id = fmt.Sprintf("%s~%d", base, i+1)
			}
			chunks = append(chunks, Chunk{ID: id, File: file, Heading: s.heading, Text: text})
		}
	}
	return chunks
}

type section struct {
	heading string // empty for text before the first heading
	lines   []string
}

func dropDirectives(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "{{#") {
			continue
		}
		out = append(out, l)
	}
	return out
}

// fenceOpen returns the fence marker if the line opens a code block.
func fenceOpen(line string) string {
	t := strings.TrimLeft(line, " \t")
	switch {
	case strings.HasPrefix(t, "```"):
		return "```"
	case strings.HasPrefix(t, "~~~"):
		return "~~~"
	}
	return ""
}

func isFenceClose(line, fence string) bool {
	return strings.HasPrefix(strings.TrimLeft(line, " \t"), fence)
}

// parseHeading recognises an ATX heading such as "## Title".
func parseHeading(line string) (string, bool) {
	n := 0
	for n < len(line) && line[n] == '#' {
		n++
	}
	if n == 0 || n > 6 || n >= len(line) || line[n] != ' ' {
		return "", false
	}
	title := strings.TrimSpace(line[n:])
	if title == "" {
		return "", false
	}
	return title, true
}

func parseSections(lines []string) []section {
	var secs []section
	cur := section{}
	fence := ""
	flush := func() {
		if cur.heading != "" || len(cur.lines) > 0 {
			secs = append(secs, cur)
		}
	}
	for _, l := range lines {
		if fence != "" {
			cur.lines = append(cur.lines, l)
			if isFenceClose(l, fence) {
				fence = ""
			}
			continue
		}
		if f := fenceOpen(l); f != "" {
			fence = f
			cur.lines = append(cur.lines, l)
			continue
		}
		if title, ok := parseHeading(l); ok {
			flush()
			cur = section{heading: title, lines: []string{l}}
			continue
		}
		cur.lines = append(cur.lines, l)
	}
	flush()
	return secs
}

func wordCount(lines []string) int {
	return len(strings.Fields(strings.Join(lines, "\n")))
}

// mergeSmall joins a section that is too short with the one after it. The
// merged section keeps the first heading. A short section at the end of a file
// is added to the one before it.
func mergeSmall(secs []section, minWords int) []section {
	var out []section
	for i := 0; i < len(secs); i++ {
		s := secs[i]
		for wordCount(s.lines) < minWords && i+1 < len(secs) {
			i++
			s.lines = append(append([]string{}, s.lines...), secs[i].lines...)
		}
		if wordCount(s.lines) < minWords && len(out) > 0 {
			last := &out[len(out)-1]
			last.lines = append(append([]string{}, last.lines...), s.lines...)
			continue
		}
		out = append(out, s)
	}
	return out
}

// blocks splits lines at blank lines, but never inside a code block.
func blocks(lines []string) []string {
	var out, cur []string
	fence := ""
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.Join(cur, "\n"))
			cur = nil
		}
	}
	for _, l := range lines {
		switch {
		case fence != "":
			cur = append(cur, l)
			if isFenceClose(l, fence) {
				fence = ""
			}
		case fenceOpen(l) != "":
			fence = fenceOpen(l)
			cur = append(cur, l)
		case strings.TrimSpace(l) == "":
			flush()
		default:
			cur = append(cur, l)
		}
	}
	flush()
	return out
}

func isEmptyFence(block string) bool {
	ls := strings.Split(block, "\n")
	if len(ls) != 2 {
		return false
	}
	f := fenceOpen(ls[0])
	return f != "" && isFenceClose(ls[1], f)
}

// contentBlocks returns the section's blocks without empty code blocks. A
// heading line alone is joined with the block after it.
func contentBlocks(lines []string) []string {
	var bs []string
	for _, b := range blocks(lines) {
		if !isEmptyFence(b) {
			bs = append(bs, b)
		}
	}
	if len(bs) > 1 && !strings.Contains(bs[0], "\n") {
		if _, ok := parseHeading(bs[0]); ok {
			bs = append([]string{bs[0] + "\n\n" + bs[1]}, bs[2:]...)
		}
	}
	if len(bs) == 1 && len(strings.Fields(bs[0])) == 0 {
		return nil
	}
	return bs
}

// pack puts blocks into chunks of at most maxWords words where it can.
func pack(bs []string, maxWords int) []string {
	var out, cur []string
	words := 0
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.Join(cur, "\n\n"))
			cur, words = nil, 0
		}
	}
	for _, b := range bs {
		w := len(strings.Fields(b))
		if words > 0 && words+w > maxWords {
			flush()
		}
		cur = append(cur, b)
		words += w
	}
	flush()
	return out
}

// sectionID builds "file#heading-slug"; a heading that repeats in a file gets
// "-1", "-2" and so on, like GitHub's anchors.
func sectionID(file, heading string, seen map[string]int) string {
	slug := slugify(heading)
	n := seen[slug]
	seen[slug]++
	if n > 0 {
		slug = fmt.Sprintf("%s-%d", slug, n)
	}
	if slug == "" {
		return file
	}
	return file + "#" + slug
}

func slugify(s string) string {
	var b strings.Builder
	prevHyphen := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			prevHyphen = false
		case r == ' ' || r == '-' || r == '_':
			if b.Len() > 0 && !prevHyphen {
				b.WriteByte('-')
				prevHyphen = true
			}
		}
	}
	return strings.TrimRight(b.String(), "-")
}
