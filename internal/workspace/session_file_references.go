package workspace

import (
	"bytes"
	"encoding/json"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

var fileReferenceParser = goldmark.New(goldmark.WithParserOptions(
	parser.WithInlineParsers(util.Prioritized(fileCitationParser{}, 200)),
)).Parser()

const fileLocation = `(?i)(?:#L?\d+(?:C\d+)?(?:-L?\d+)?|:\d+(?::\d+)?)`
const fileCitationMarker = ":codex-file-citation{"

var (
	codexFileCitation      = regexp.MustCompile(`^:codex-file-citation\{((?:[^"{}\r\n]|"(?:[^"\\\r\n]|\\.)*")*)\}`)
	codexCitationAttribute = regexp.MustCompile(`^[ \t]*([A-Za-z_][\w-]*)=("(?:[^"\\\r\n]|\\.)*")`)
	fileLocationPrefix     = regexp.MustCompile(`^` + fileLocation)
	linkLocationSuffix     = regexp.MustCompile(fileLocation + `$`)
	// 裸链接中的标点可能是文件名的一部分，不能截断后授权给同前缀的文件。
	bareFileURL = regexp.MustCompile("(?i)file://[^\\s<>\"`]+")
)

type fileCitation struct {
	ast.BaseInline
	path string
}

var fileCitationKind = ast.NewNodeKind("FileCitation")

func (*fileCitation) Kind() ast.NodeKind { return fileCitationKind }
func (n *fileCitation) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, nil, nil)
}

type fileCitationParser struct{}

func (fileCitationParser) Trigger() []byte { return []byte{':'} }

func (fileCitationParser) Parse(_ ast.Node, reader text.Reader, _ parser.Context) ast.Node {
	line, _ := reader.PeekLine()
	if !bytes.HasPrefix(line, []byte(fileCitationMarker)) {
		return nil
	}
	match := codexFileCitation.FindSubmatch(line)
	if match == nil {
		return nil
	}
	// Keep citation attributes out of the surrounding literal text.
	reader.Advance(len(match[0]))
	return &fileCitation{path: citationPath(string(match[1]))}
}

func citationPath(attributes string) string {
	values := map[string]string{}
	for strings.Trim(attributes, " \t") != "" {
		attribute := codexCitationAttribute.FindStringSubmatch(attributes)
		if attribute == nil {
			return ""
		}
		var value string
		_, duplicate := values[attribute[1]]
		if duplicate || json.Unmarshal([]byte(attribute[2]), &value) != nil {
			return ""
		}
		values[attribute[1]] = value
		attributes = attributes[len(attribute[0]):]
		if attributes != "" && attributes[0] != ' ' && attributes[0] != '\t' {
			return ""
		}
	}
	return values["path"]
}

// Interpret each link as a single destination. Its encoded spelling, label and
// title do not count as additional literal file references.
func textReferencesFile(value, path string) bool {
	if !strings.ContainsAny(value, "[<") && !strings.Contains(value, fileCitationMarker) {
		return plainTextReferencesFile(value, path)
	}
	source := []byte(value)
	doc := fileReferenceParser.Parse(text.NewReader(source))
	var literal strings.Builder
	linked := false
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			if node.Type() == ast.TypeBlock || node.Kind() == ast.KindCodeSpan {
				literal.WriteByte('\n')
			}
			return ast.WalkContinue, nil
		}
		var href string
		switch n := node.(type) {
		case *ast.Link:
			href = string(util.URLEscape(n.Destination, true))
		case *ast.Image:
			href = string(util.URLEscape(n.Destination, true))
		case *ast.AutoLink:
			href = string(util.URLEscape(n.URL(source), false))
		case *fileCitation:
			href = n.path
		case *ast.RawHTML, *ast.HTMLBlock:
		case *ast.Text:
			literal.Write(n.Segment.Value(source))
			if n.SoftLineBreak() || n.HardLineBreak() {
				literal.WriteByte('\n')
			}
			return ast.WalkContinue, nil
		case *ast.CodeSpan:
			literal.WriteByte('\n')
			return ast.WalkContinue, nil
		case *ast.CodeBlock, *ast.FencedCodeBlock:
			for i := 0; i < node.Lines().Len(); i++ {
				line := node.Lines().At(i)
				literal.Write(line.Value(source))
			}
			return ast.WalkSkipChildren, nil
		default:
			return ast.WalkContinue, nil
		}
		if linkReferencesFile(href, path) {
			linked = true
			return ast.WalkStop, nil
		}
		literal.WriteByte('\n')
		return ast.WalkSkipChildren, nil
	})
	return linked || plainTextReferencesFile(literal.String(), path)
}

func linkReferencesFile(href, path string) bool {
	href = strings.TrimSpace(href)
	if len(href) >= 5 && strings.EqualFold(href[:5], "file:") {
		uri, err := url.Parse(href)
		if err != nil || uri.Opaque != "" || uri.User != nil || uri.Host != "" && !strings.EqualFold(uri.Host, "localhost") {
			return false
		}
		href = uri.EscapedPath()
		if uri.Fragment != "" {
			href += "#" + uri.EscapedFragment()
		}
	}
	decoded, err := url.PathUnescape(href)
	if err != nil || !utf8.ValidString(decoded) || strings.ContainsFunc(decoded, func(r rune) bool { return r < ' ' }) {
		return false
	}
	if location := linkLocationSuffix.FindStringIndex(decoded); location != nil {
		decoded = decoded[:location[0]]
	} else if hash := strings.IndexByte(decoded, '#'); hash >= 0 {
		decoded = decoded[:hash]
	}
	decoded = strings.ReplaceAll(decoded, `\`, `/`)
	if strings.HasPrefix(decoded, "//") {
		return false
	}
	if isWindowsDrivePath(path) && strings.HasPrefix(decoded, "/") && isWindowsDrivePath(decoded[1:]) {
		decoded = decoded[1:]
	}
	return decoded == filepath.ToSlash(path)
}

func fileReferenceBoundary(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune("\"'`<>[](){},;", r)
}

func plainTextReferencesFile(text, path string) bool {
	start := 0
	for _, link := range bareFileURL.FindAllStringIndex(text, -1) {
		before, _ := utf8.DecodeLastRuneInString(text[:link[0]])
		if link[0] != 0 && !fileReferenceBoundary(before) {
			continue
		}
		if literalReferencesFile(text[start:link[0]], path) || linkReferencesFile(text[link[0]:link[1]], path) {
			return true
		}
		start = link[1]
	}
	return literalReferencesFile(text[start:], path)
}

// Shell output and tool arguments can contain literal filesystem names. Match
// their exact spelling, including percent signs, at complete path boundaries.
func literalReferencesFile(text, path string) bool {
	slashed := filepath.ToSlash(path)
	variants := []string{path, slashed}
	if isWindowsDrivePath(path) {
		native := strings.ReplaceAll(slashed, "/", `\`)
		variants = []string{slashed, native, "/" + slashed, "/" + native}
	}
	for _, variant := range variants {
		for offset := 0; variant != "" && offset < len(text); {
			i := strings.Index(text[offset:], variant)
			if i < 0 {
				break
			}
			start := offset + i
			offset = start + len(variant)
			before, _ := utf8.DecodeLastRuneInString(text[:start])
			if start != 0 && !fileReferenceBoundary(before) {
				continue
			}
			after := text[offset:]
			if strings.HasPrefix(after, ":") || strings.HasPrefix(after, "#") {
				if location := fileLocationPrefix.FindStringIndex(after); location != nil {
					after = after[location[1]:]
				}
			}
			next, _ := utf8.DecodeRuneInString(after)
			if after == "" || fileReferenceBoundary(next) || after == "." || strings.HasPrefix(after, ". ") || strings.HasPrefix(after, ".\n") {
				return true
			}
		}
	}
	return false
}
