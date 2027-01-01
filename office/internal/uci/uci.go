// Package uci reads OpenWrt's UCI files. It only reads: this feature never writes
// another package's configuration, and its own file is the administrator's.
package uci

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// Section is one "config <type> '<name>'" block. Name is empty for an anonymous section.
type Section struct {
	Type    string
	Name    string
	Options map[string]string
	Lists   map[string][]string
}

// Get returns an option, or def when it is not set.
func (s Section) Get(key, def string) string {
	if v, ok := s.Options[key]; ok {
		return v
	}
	return def
}

// Values returns an option given as a list, or as one option holding words.
func (s Section) Values(key string) []string {
	if l, ok := s.Lists[key]; ok {
		return l
	}
	return strings.Fields(s.Options[key])
}

// Load reads a UCI file. A missing file is an error that satisfies os.IsNotExist.
func Load(path string) ([]Section, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Section
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for n := 1; sc.Scan(); n++ {
		words, err := split(sc.Text())
		if err != nil {
			return nil, fmt.Errorf("%s line %d: %w", path, n, err)
		}
		if len(words) == 0 {
			continue
		}
		bad := func() error { return fmt.Errorf("%s line %d: cannot read this line", path, n) }
		switch words[0] {
		case "package":
		case "config":
			if len(words) < 2 || len(words) > 3 {
				return nil, bad()
			}
			s := Section{Type: words[1], Options: map[string]string{}, Lists: map[string][]string{}}
			if len(words) == 3 {
				s.Name = words[2]
			}
			out = append(out, s)
		case "option", "list":
			if len(words) != 3 || len(out) == 0 {
				return nil, bad()
			}
			s := out[len(out)-1]
			if words[0] == "option" {
				s.Options[words[1]] = words[2]
			} else {
				s.Lists[words[1]] = append(s.Lists[words[1]], words[2])
			}
		default:
			return nil, bad()
		}
	}
	return out, sc.Err()
}

// split breaks a line into words with UCI's quoting: '...', "..." with backslash escapes,
// and # starting a comment outside quotes.
func split(line string) ([]string, error) {
	var words []string
	var cur strings.Builder
	in := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			if in {
				words, in = append(words, cur.String()), false
				cur.Reset()
			}
		case c == '#' && !in:
			return words, nil
		case c == '\'' || c == '"':
			in = true
			end := false
			for i++; i < len(line); i++ {
				if line[i] == c {
					end = true
					break
				}
				if c == '"' && line[i] == '\\' && i+1 < len(line) {
					i++
				}
				cur.WriteByte(line[i])
			}
			if !end {
				return nil, fmt.Errorf("a quote is not closed")
			}
		case c == '\\' && i+1 < len(line):
			in = true
			i++
			cur.WriteByte(line[i])
		default:
			in = true
			cur.WriteByte(c)
		}
	}
	if in {
		words = append(words, cur.String())
	}
	return words, nil
}
