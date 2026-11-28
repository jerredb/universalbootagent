package bootchain

import (
	"bufio"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// EfiEntry is one parsed `efibootmgr -v` entry.
type EfiEntry struct {
	ID, Title, DevicePath, Loader string
	Active                        bool
	PartNum                       int
	PartGUID                      string
}

type EfiInfo struct {
	Current, Next string
	Order         []string
	Entries       map[string]EfiEntry
}

var (
	efiEntryRe = regexp.MustCompile(`^Boot([0-9A-Fa-f]{4})(\*?)\s+(.*)$`)
	hdRe       = regexp.MustCompile(`HD\((\d+),(?:GPT|MBR),([^,)]+)`)
	fileRe     = regexp.MustCompile(`(?:File\(|/)(\\[^{)]*?\.[Ee][Ff][Ii])`)
)

// ParseEfibootmgr parses `efibootmgr -v` output.
func ParseEfibootmgr(s string) EfiInfo {
	info := EfiInfo{Entries: map[string]EfiEntry{}}
	sc := bufio.NewScanner(strings.NewReader(s))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "BootCurrent:"):
			info.Current = strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(line, "BootCurrent:")))
		case strings.HasPrefix(line, "BootNext:"):
			info.Next = strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(line, "BootNext:")))
		case strings.HasPrefix(line, "BootOrder:"):
			for _, id := range strings.Split(strings.TrimSpace(strings.TrimPrefix(line, "BootOrder:")), ",") {
				if id = strings.TrimSpace(id); id != "" {
					info.Order = append(info.Order, strings.ToUpper(id))
				}
			}
		default:
			m := efiEntryRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			e := EfiEntry{ID: strings.ToUpper(m[1]), Active: m[2] == "*"}
			rest := m[3]
			// verbose form: "<title>\t<device path>"; plain form has no tab.
			if i := strings.Index(rest, "\t"); i >= 0 {
				e.Title, e.DevicePath = strings.TrimSpace(rest[:i]), rest[i+1:]
			} else {
				e.Title = strings.TrimSpace(rest)
			}
			if h := hdRe.FindStringSubmatch(e.DevicePath); h != nil {
				e.PartNum, _ = strconv.Atoi(h[1])
				e.PartGUID = strings.ToLower(h[2])
			}
			if f := fileRe.FindStringSubmatch(e.DevicePath); f != nil {
				e.Loader = f[1]
			}
			info.Entries[e.ID] = e
		}
	}
	return info
}

// Ordered returns entries in BootOrder first, then any unordered ones sorted by ID.
func (i EfiInfo) Ordered() []EfiEntry {
	var out []EfiEntry
	seen := map[string]bool{}
	for _, id := range i.Order {
		if e, ok := i.Entries[id]; ok {
			out = append(out, e)
			seen[id] = true
		}
	}
	var rest []string
	for id := range i.Entries {
		if !seen[id] {
			rest = append(rest, id)
		}
	}
	sort.Strings(rest)
	for _, id := range rest {
		out = append(out, i.Entries[id])
	}
	return out
}

var (
	menuRe    = regexp.MustCompile(`^\s*(menuentry|submenu)\s+(?:'([^']*)'|"([^"]*)")`)
	defaultRe = regexp.MustCompile(`^\s*set\s+default=["']?([^"'\s]*)`)
)

// ParseGrubCfg extracts the ordered menu tree and marks the configured
// default (index, "saved" via savedEntry from grubenv, or a title path).
func ParseGrubCfg(cfg, savedEntry string) []Entry {
	var root []Entry
	stack := []*[]Entry{&root}
	depth := 0
	var closeAt []int // brace depth at which each open submenu closes
	def := ""
	for _, line := range strings.Split(cfg, "\n") {
		t := strings.TrimSpace(line)
		if m := defaultRe.FindStringSubmatch(line); m != nil && def == "" {
			def = m[1]
		}
		if m := menuRe.FindStringSubmatch(line); m != nil {
			title := m[2]
			if title == "" {
				title = m[3]
			}
			cur := stack[len(stack)-1]
			*cur = append(*cur, Entry{Title: title})
			if m[1] == "submenu" {
				stack = append(stack, &(*cur)[len(*cur)-1].Sub)
				closeAt = append(closeAt, depth)
			}
		}
		depth += strings.Count(t, "{") - strings.Count(t, "}")
		for len(closeAt) > 0 && depth <= closeAt[len(closeAt)-1] {
			closeAt = closeAt[:len(closeAt)-1]
			stack = stack[:len(stack)-1]
		}
	}
	if def == "saved" || strings.Contains(def, "saved_entry") {
		def = savedEntry
	}
	markDefault(root, def)
	return root
}

func markDefault(list []Entry, def string) {
	if def == "" {
		def = "0"
	}
	parts := strings.Split(def, ">")
	for pi, p := range parts {
		idx := -1
		if n, err := strconv.Atoi(p); err == nil && n >= 0 && n < len(list) {
			idx = n
		} else {
			for i, e := range list {
				if e.Title == p {
					idx = i
					break
				}
			}
		}
		if idx < 0 {
			return
		}
		list[idx].Default = true
		if pi == len(parts)-1 && len(list[idx].Sub) > 0 {
			markDefault(list[idx].Sub, "0")
			return
		}
		list = list[idx].Sub
	}
}

// ParseGrubenvSavedEntry reads saved_entry from a grubenv file body.
func ParseGrubenvSavedEntry(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(l, "saved_entry=") {
			return strings.TrimSpace(strings.TrimPrefix(l, "saved_entry="))
		}
	}
	return ""
}

// BCDBlock is one `bcdedit /enum` section.
type BCDBlock struct {
	Header string
	Fields map[string][]string
}

// ParseBcdedit splits bcdedit output into blocks; multi-valued keys such as
// displayorder keep their values in order.
func ParseBcdedit(s string) []BCDBlock {
	var blocks []BCDBlock
	var cur *BCDBlock
	lastKey := ""
	for _, raw := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		if strings.TrimSpace(raw) == "" {
			cur, lastKey = nil, ""
			continue
		}
		if strings.HasPrefix(raw, "---") {
			continue
		}
		if cur == nil {
			blocks = append(blocks, BCDBlock{Header: strings.TrimSpace(raw), Fields: map[string][]string{}})
			cur = &blocks[len(blocks)-1]
			continue
		}
		if raw[0] == ' ' || raw[0] == '\t' {
			if lastKey != "" {
				cur.Fields[lastKey] = append(cur.Fields[lastKey], strings.TrimSpace(raw))
			}
			continue
		}
		f := strings.Fields(raw)
		val := strings.TrimSpace(strings.TrimPrefix(raw, f[0]))
		cur.Fields[f[0]] = append(cur.Fields[f[0]], val)
		lastKey = f[0]
	}
	return blocks
}
