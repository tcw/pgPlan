package schema

import (
	"regexp"
	"strings"
)

// Split cuts an SQL script into statements. It understands strings, quoted
// names, dollar quotes and comments, and leaves out psql commands and the rows
// that a dump carries after "copy ... from stdin".
func Split(script string) []string {
	var out []string
	start, i, n := 0, 0, len(script)
	add := func(end int) string {
		s := strings.TrimSpace(script[start:end])
		if Bare(s) != "" {
			out = append(out, s)
			return s
		}
		return ""
	}
	for i < n {
		c := script[i]
		switch {
		case c == '\\' && Bare(script[start:i]) == "" && (i == 0 || script[i-1] == '\n'):
			i = lineEnd(script, i)
			start = i
		case c == '-' && strings.HasPrefix(script[i:], "--"):
			i = lineEnd(script, i)
		case c == '/' && strings.HasPrefix(script[i:], "/*"):
			i = commentEnd(script, i)
		case c == '\'':
			escapes := i > 0 && (script[i-1] == 'E' || script[i-1] == 'e') && (i < 2 || !wordByte(script[i-2]))
			i = quoteEnd(script, i, '\'', escapes)
		case c == '"':
			i = quoteEnd(script, i, '"', false)
		case c == '$' && (i == 0 || !wordByte(script[i-1])):
			i = dollarEnd(script, i)
		case c == ';':
			s := add(i)
			i++
			if copyIn.MatchString(Bare(s)) {
				i = copyEnd(script, i)
			}
			start = i
		default:
			i++
		}
	}
	add(n)
	return out
}

var copyIn = regexp.MustCompile(`(?is)^copy\s.*\sfrom\s+stdin\b`)

func wordByte(b byte) bool {
	return b == '_' || b == '$' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80
}

func lineEnd(s string, i int) int {
	if j := strings.IndexByte(s[i:], '\n'); j >= 0 {
		return i + j + 1
	}
	return len(s)
}

func commentEnd(s string, i int) int {
	depth := 0
	for i < len(s) {
		switch {
		case strings.HasPrefix(s[i:], "/*"):
			depth++
			i += 2
		case strings.HasPrefix(s[i:], "*/"):
			depth--
			i += 2
			if depth == 0 {
				return i
			}
		default:
			i++
		}
	}
	return i
}

func quoteEnd(s string, i int, q byte, escapes bool) int {
	for i++; i < len(s); i++ {
		if escapes && s[i] == '\\' {
			i++
		} else if s[i] == q {
			if i+1 < len(s) && s[i+1] == q {
				i++
				continue
			}
			return i + 1
		}
	}
	return len(s)
}

var dollarTag = regexp.MustCompile(`^\$([A-Za-z_\x80-\xff][A-Za-z0-9_\x80-\xff]*)?\$`)

func dollarEnd(s string, i int) int {
	tag := dollarTag.FindString(s[i:])
	if tag == "" {
		return i + 1
	}
	if j := strings.Index(s[i+len(tag):], tag); j >= 0 {
		return i + len(tag) + j + len(tag)
	}
	return len(s)
}

func copyEnd(s string, i int) int {
	for i < len(s) {
		end := lineEnd(s, i)
		if strings.TrimRight(s[i:end], "\r\n") == `\.` {
			return end
		}
		i = end
	}
	return i
}

// Bare removes the comments and spaces in front of a statement.
func Bare(s string) string {
	for {
		s = strings.TrimSpace(s)
		switch {
		case strings.HasPrefix(s, "--"):
			s = s[lineEnd(s, 0):]
		case strings.HasPrefix(s, "/*"):
			s = s[commentEnd(s, 0):]
		default:
			return s
		}
	}
}

var (
	shapes = regexp.MustCompile(`(?i)^(create\s+(or\s+replace\s+)?(unlogged\s+)?(table|type|domain|schema|extension|sequence|function|(unique\s+)?index)\b|alter\s+(table|type|domain|sequence|index)\b|drop\s+(table|type|domain|schema|index|sequence|function)\b|do\s|set\s+search_path\b)`)
	noise  = regexp.MustCompile(`(?is)^alter\s.*\s(owner\s+to|(enable|disable|force)\s+(row|trigger|rule)|replica\s+identity|validate\s+constraint)\b`)
	left   = regexp.MustCompile(`(?i)^create\s+(or\s+replace\s+)?((materialized\s+|recursive\s+)?view|trigger|policy|rule|procedure|aggregate|foreign)\b`)
)

// ShapesSchema reports whether a statement affects tables, and leftOut names
// the kind of thing it makes when pg4sight does not support it.
func ShapesSchema(statement string) (yes bool, leftOut string) {
	s := Bare(statement)
	if m := left.FindStringSubmatch(s); m != nil {
		return false, strings.ToLower(strings.Join(strings.Fields(m[2]), " "))
	}
	return shapes.MatchString(s) && !noise.MatchString(s), ""
}
