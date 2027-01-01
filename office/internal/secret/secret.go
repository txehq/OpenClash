// Package secret keeps subscription links, Wi-Fi passwords and tokens out of logs, errors
// and the 90-day log.
package secret

import (
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Hidden is what a secret prints as.
const Hidden = "<secret>"

// Text is a secret string. Every way of printing it gives Hidden; Reveal is the only way
// out. JSON keeps the value, because the 0600 state file needs it: API answers are built
// from separate types that have no field of this type.
type Text string

func (t Text) Reveal() string             { return string(t) }
func (t Text) String() string             { return Hidden }
func (t Text) GoString() string           { return Hidden }
func (t Text) LogValue() slog.Value       { return slog.StringValue(Hidden) }
func (t Text) Format(s fmt.State, _ rune) { _, _ = s.Write([]byte(Hidden)) }

var (
	links  = regexp.MustCompile(`(?i)[a-z][a-z0-9+.\-]*(?::|%3a)(?://|\\/\\/|%2f%2f)[^\s"'<>]+`)
	tokens = regexp.MustCompile(`eyJ[A-Za-z0-9_\-]*\.[A-Za-z0-9_\-]*\.?[A-Za-z0-9_\-]*`)
)

// Scrub removes every link, every token and the given secrets from text that will be
// logged or shown. For a secret that is a link, its path and query are removed on their
// own too: an HTTP client may print them without the host.
func Scrub(s string, known ...Text) string {
	var find []string
	for _, k := range known {
		v := k.Reveal()
		if v == "" {
			continue
		}
		parts := []string{v, url.QueryEscape(v), url.PathEscape(v)}
		if u, err := url.Parse(v); err == nil && u.Host != "" {
			parts = append(parts, u.RequestURI(), u.EscapedPath(), u.Path, u.RawQuery)
			for _, seg := range strings.Split(u.Path, "/") {
				if len(seg) >= 8 {
					parts = append(parts, seg)
				}
			}
			for _, vs := range u.Query() {
				parts = append(parts, vs...)
			}
			if p, ok := u.User.Password(); ok {
				parts = append(parts, p)
			}
		}
		for _, p := range parts {
			if len(p) >= 6 || p == v {
				find = append(find, p)
			}
		}
	}
	// in one pass, longest first: what was put in is not searched again
	slices.SortFunc(find, func(a, b string) int { return len(b) - len(a) })
	var pairs []string
	for _, p := range slices.Compact(find) {
		pairs = append(pairs, p, Hidden)
	}
	s = strings.NewReplacer(pairs...).Replace(s)
	return tokens.ReplaceAllString(links.ReplaceAllString(s, "<link>"), "<token>")
}
