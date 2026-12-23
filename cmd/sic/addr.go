package main

import (
	"fmt"
	"strings"
)

func parseTarget(s string) (host string, hops []string) {
	for i := 0; i < len(s); i++ {
		if s[i] == '/' {
			host = s[:i]
			hops = splitHops(s[i+1:])
			return
		}
	}
	host = s
	hops = nil
	return
}

func splitHops(s string) []string {
	// Keep empty segments (e.g. "host/" or "host//ct") so resolveVerbs/verbFor
	// fails loud instead of silently dropping hops or collapsing into "--".
	var hops []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '/' {
			hops = append(hops, s[start:i])
			start = i + 1
		}
	}
	hops = append(hops, s[start:])
	return hops
}

func validateHopName(name string) error {
	if name == "" {
		return fmt.Errorf("empty container hop name in target")
	}
	if strings.HasPrefix(name, "-") {
		return fmt.Errorf("invalid container hop name %q: must not start with '-'", name)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c <= ' ' || c == 0x7f {
			return fmt.Errorf("invalid container hop name %q: contains whitespace or control character", name)
		}
	}
	return nil
}

func verbFor(runtime, name string) (string, error) {
	if err := validateHopName(name); err != nil {
		return "", err
	}
	switch runtime {
	case "incus":
		return "incus exec " + name + " --", nil
	case "docker":
		// -i is mandatory: without it docker exec does not attach stdin,
		// so the inner sicd gets immediate EOF and fails.
		return "docker exec -i " + name, nil
	case "pct":
		return "pct exec " + name + " --", nil
	default:
		return "", fmt.Errorf("unknown runtime: %s", runtime)
	}
}

func resolveVerbs(hops []string, nest []string) ([]string, error) {
	if len(hops) > len(nest) {
		return nil, fmt.Errorf("too many hops for this host's nest depth")
	}
	if len(hops) == 0 {
		return []string{}, nil
	}
	verbs := make([]string, len(hops))
	for i, hop := range hops {
		verb, err := verbFor(nest[i], hop)
		if err != nil {
			return nil, err
		}
		verbs[i] = verb
	}
	return verbs, nil
}

// lookupHostNest resolves a target's ssh host string against hosts.toml stanzas.
// Tries exact match first, then strips any leading "user@", then tries the short
// hostname before the first "." (so "root@data.fritz.box/130" finds "[data]").
func lookupHostNest(cfg map[string][]string, host string) ([]string, bool) {
	if nest, ok := cfg[host]; ok {
		return nest, true
	}
	h := host
	if at := strings.LastIndexByte(h, '@'); at >= 0 {
		h = h[at+1:]
		if nest, ok := cfg[h]; ok {
			return nest, true
		}
	}
	if dot := strings.IndexByte(h, '.'); dot > 0 {
		if nest, ok := cfg[h[:dot]]; ok {
			return nest, true
		}
	}
	return nil, false
}

// stripTOMLComment removes a trailing '#' comment outside single or double quotes.
func stripTOMLComment(line string) string {
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if quote == '"' && c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '#' {
			return line[:i]
		}
	}
	return line
}

func parseTOMLStringArray(raw string, lineNo int) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "[") || !strings.HasSuffix(raw, "]") {
		return nil, fmt.Errorf("hosts.toml:%d: nest must be an array [...]", lineNo)
	}
	inner := strings.TrimSpace(raw[1 : len(raw)-1])
	if inner == "" {
		return []string{}, nil
	}
	var items []string
	i := 0
	for i < len(inner) {
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t') {
			i++
		}
		if i >= len(inner) {
			break
		}
		q := inner[i]
		if q != '"' && q != '\'' {
			return nil, fmt.Errorf("hosts.toml:%d: expected quoted string in nest array", lineNo)
		}
		i++
		start := i
		closed := false
		for i < len(inner) {
			if inner[i] == q {
				closed = true
				break
			}
			i++
		}
		if !closed {
			return nil, fmt.Errorf("hosts.toml:%d: unterminated string in nest array", lineNo)
		}
		items = append(items, inner[start:i])
		i++ // consume closing quote
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t') {
			i++
		}
		if i < len(inner) {
			if inner[i] != ',' {
				return nil, fmt.Errorf("hosts.toml:%d: expected ',' in nest array", lineNo)
			}
			i++
		}
	}
	return items, nil
}

func parseHostsConfig(data string) (map[string][]string, error) {
	cfg := make(map[string][]string)
	lines := strings.Split(data, "\n")
	var currentHost string
	for idx, rawLine := range lines {
		lineNo := idx + 1
		line := strings.TrimSpace(stripTOMLComment(rawLine))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") {
				return nil, fmt.Errorf("hosts.toml:%d: malformed stanza header %q", lineNo, line)
			}
			host := strings.TrimSpace(line[1 : len(line)-1])
			if host == "" {
				return nil, fmt.Errorf("hosts.toml:%d: empty stanza header", lineNo)
			}
			currentHost = host
			if _, ok := cfg[currentHost]; !ok {
				cfg[currentHost] = nil
			}
			continue
		}
		eqIdx := strings.IndexByte(line, '=')
		if eqIdx < 0 {
			return nil, fmt.Errorf("hosts.toml:%d: expected key = value, got %q", lineNo, line)
		}
		key := strings.TrimSpace(line[:eqIdx])
		val := strings.TrimSpace(line[eqIdx+1:])
		if currentHost == "" {
			return nil, fmt.Errorf("hosts.toml:%d: key %q outside any [host] stanza", lineNo, key)
		}
		if key != "nest" {
			return nil, fmt.Errorf("hosts.toml:%d: unknown key %q in [%s]", lineNo, key, currentHost)
		}
		items, err := parseTOMLStringArray(val, lineNo)
		if err != nil {
			return nil, err
		}
		cfg[currentHost] = items
	}
	return cfg, nil
}
