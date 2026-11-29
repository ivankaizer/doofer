package action

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// MaxURLLen bounds a web address passed as a run value.
const MaxURLLen = 2048

// NormalizeURL checks that s is a plain web address and returns the form
// that is handed to the PC. It is the whole gate for a "url" parameter, on
// the server and again on the PC:
//
//   - only http and https, written out with "//host": no file:, javascript:,
//     data: or app schemes, and nothing relative;
//   - no user:password@ part (it disguises the real host);
//   - a host of letters, digits, "-", "." and "_", or an IP address;
//   - every character outside a small safe set is percent-encoded, so the
//     result has no spaces, quotes or control characters and stays a single
//     argument wherever the PC's browser command line puts it.
//
// Normalizing twice gives the same result.
func NormalizeURL(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("a web address is required")
	}
	if len(s) > MaxURLLen {
		return "", fmt.Errorf("the web address is longer than %d characters", MaxURLLen)
	}
	if err := cleanText(s, false); err != nil {
		return "", fmt.Errorf("the web address %w", err)
	}
	// A stray "%" ("100%") is not an escape; make it one so it parses.
	u, err := url.Parse(escapeStrayPercents(s))
	if err != nil {
		return "", errors.New("that is not a web address")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("only http:// and https:// addresses can be opened")
	}
	if u.Opaque != "" || u.Host == "" {
		return "", errors.New("the web address needs a host, like https://example.com")
	}
	if u.User != nil {
		return "", errors.New("a web address with a user name or password in it can't be opened")
	}
	host, err := normalizeHost(u.Hostname(), u.Port())
	if err != nil {
		return "", err
	}
	out := u.Scheme + "://" + host + escapeURLPart(u.EscapedPath())
	if u.RawQuery != "" {
		out += "?" + escapeURLPart(u.RawQuery)
	}
	if u.Fragment != "" {
		out += "#" + escapeURLPart(u.EscapedFragment())
	}
	if len(out) > MaxURLLen {
		return "", fmt.Errorf("the web address is longer than %d characters", MaxURLLen)
	}
	return out, nil
}

func normalizeHost(name, port string) (string, error) {
	bad := errors.New("the web address has a host name that can't be used")
	if name == "" || strings.HasPrefix(name, "-") {
		return "", bad
	}
	for _, r := range port {
		if r < '0' || r > '9' {
			return "", bad
		}
	}
	host := strings.ToLower(name)
	if strings.Contains(name, ":") {
		// IPv6, written in brackets. No zone: "%25eth0" has no use here.
		addr, err := netip.ParseAddr(name)
		if err != nil || addr.Zone() != "" {
			return "", bad
		}
		host = "[" + addr.String() + "]"
	} else {
		for _, r := range host {
			if r != '-' && r != '.' && r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
				return "", bad
			}
		}
	}
	if port != "" {
		host += ":" + port
	}
	return host, nil
}

// escapeURLPart percent-encodes every byte that is not plainly safe in a
// URL's path, query or fragment. Existing %XX escapes are kept; a stray "%"
// becomes %25. Quotes, spaces, backslashes, "<>^|`{}" and all non-ASCII
// bytes are encoded.
func escapeURLPart(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			strings.IndexByte("-._~:/?#[]@!$&()*+,;=", c) >= 0:
			b.WriteByte(c)
		case c == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]):
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		}
	}
	return b.String()
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// escapeStrayPercents turns every "%" that does not start a %XX escape into
// "%25".
func escapeStrayPercents(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		b.WriteByte(s[i])
		if s[i] == '%' && !(i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2])) {
			b.WriteString("25")
		}
	}
	return b.String()
}

var urlInTextRE = regexp.MustCompile(`(?i)\bhttps?://[^\s<>"]+`)

// FindURL returns the first web address in free text, normalized. Phones
// often share a link inside a sentence ("Look at this https://… !") rather
// than on its own.
func FindURL(text string) (string, bool) {
	for _, m := range urlInTextRE.FindAllString(text, 8) {
		if u, err := NormalizeURL(trimURLTail(m)); err == nil {
			return u, true
		}
	}
	return "", false
}

// trimURLTail drops punctuation that belongs to the sentence around a link,
// and a closing bracket that was never opened inside it.
func trimURLTail(s string) string {
	for s != "" {
		last := s[len(s)-1]
		switch {
		case strings.IndexByte(".,;:!?'", last) >= 0:
		case last == ')' && strings.Count(s, "(") < strings.Count(s, ")"):
		case last == ']' && strings.Count(s, "[") < strings.Count(s, "]"):
		default:
			// Typographic quotes and brackets are multi-byte.
			if t := strings.TrimRight(s, "»”’…"); t != s {
				s = t
				continue
			}
			return s
		}
		s = s[:len(s)-1]
	}
	return s
}
