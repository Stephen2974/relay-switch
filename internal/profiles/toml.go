package profiles

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

var (
	bare    = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	errTOML = errors.New("无法安全合并 Codex 配置。请检查 TOML 表结构，或改用自定义文件。")
)

func keyName(parts []string) string {
	var names []string
	for _, part := range parts {
		if !bare.MatchString(part) {
			escaped, _ := json.Marshal(part)
			part = string(escaped)
		}
		names = append(names, part)
	}
	return strings.Join(names, ".")
}

func lookup(doc object, path []string) any {
	var v any = doc
	for _, part := range path {
		m, ok := v.(object)
		if !ok {
			return nil
		}
		v = m[part]
	}
	return v
}

func inline(v any) (string, error) {
	var b bytes.Buffer
	err := toml.NewEncoder(&b).SetTablesInline(true).Encode(object{"x": v})
	if err != nil || !strings.HasPrefix(b.String(), "x = ") {
		return "", errTOML
	}
	return strings.TrimSuffix(b.String()[4:], "\n"), nil
}

type change struct {
	start, end  int
	replacement string
}

// Parse old declarations in source order. Each unchanged value, unrelated table,
// whitespace sequence and standalone comment stays byte-for-byte intact.
// Only the AST exposes whether "foo.bar" is a quoted key or two nested keys.
type tomlEdits struct {
	source   string
	want     object
	complete map[string]bool
	headers  map[string]int
	changes  []change
	extra    strings.Builder
	eol      string
}

func (ed *tomlEdits) scan(old object) error {
	var p unstable.Parser
	p.Reset([]byte(ed.source))
	var section []string
	var array []string
	var sameArray bool
	for p.NextExpression() {
		n := p.Expression()
		var key []string
		for it := n.Key(); it.Next(); {
			key = append(key, string(it.Node().Data))
		}
		if n.Kind == unstable.KeyValue {
			key = append(slices.Clone(section), key...)
		} else {
			section = key
		}
		start, end := int(n.Raw.Offset), int(n.Raw.Offset+n.Raw.Length)
		if n.Kind != unstable.KeyValue {
			start = int(n.Child().Raw.Offset)
			end = start
		}
		start = strings.LastIndexByte(ed.source[:start], '\n') + 1
		if i := strings.IndexByte(ed.source[end:], '\n'); i >= 0 {
			end += i + 1
		} else {
			end = len(ed.source)
		}

		// Arrays of tables are a single replaceable value in the merge model.
		if len(array) > 0 && (len(key) < len(array) || !slices.Equal(key[:len(array)], array)) {
			array = nil
		}
		if n.Kind == unstable.ArrayTable && array == nil {
			array = key
			sameArray = reflect.DeepEqual(lookup(old, key), lookup(ed.want, key))
			if sameArray {
				ed.complete[keyName(key)] = true
			}
		}
		if array != nil {
			if !sameArray {
				ed.changes = append(ed.changes, change{start, end, ""})
			}
			continue
		}
		v := lookup(ed.want, key)
		if n.Kind == unstable.Table {
			if _, ok := v.(object); ok {
				ed.headers[keyName(key)] = end
			} else {
				ed.changes = append(ed.changes, change{start, end, ""})
			}
			continue
		}
		if v == nil {
			ed.changes = append(ed.changes, change{start, end, ""})
			continue
		}
		ed.complete[keyName(key)] = true
		if !reflect.DeepEqual(lookup(old, key), v) {
			value, err := inline(v)
			if err != nil {
				return err
			}
			// Container values expose only their opening bracket. The parent
			// assignment spans through the last byte of the complete value.
			ed.changes = append(ed.changes, change{int(n.Value().Raw.Offset), int(n.Raw.Offset + n.Raw.Length), value})
		}
	}
	if p.Error() != nil {
		return errTOML
	}
	return nil
}

// Write new values in the nearest explicit table. Never reopen a table or
// append a scalar under the wrong header, including with dotted keys.
func (ed *tomlEdits) missing(doc object, path []string, scope, offset int) error {
	for _, k := range slices.Sorted(maps.Keys(doc)) {
		key := append(path, k)
		name := keyName(key)
		if ed.complete[name] {
			continue
		}
		v := doc[k]
		if child, ok := v.(object); ok {
			if pos, declared := ed.headers[name]; declared {
				if err := ed.missing(child, key, len(key), pos); err != nil {
					return err
				}
			} else if len(child) > 0 {
				if err := ed.missing(child, key, scope, offset); err != nil {
					return err
				}
			} else {
				ed.extra.WriteString(ed.eol + "[" + name + "]" + ed.eol)
			}
			continue
		}
		value, err := inline(v)
		if err != nil {
			return err
		}
		line := keyName(key[scope:]) + " = " + value + ed.eol
		ed.changes = append(ed.changes, change{offset, offset, line})
	}
	return nil
}

func editTOML(before *string, want object) (*string, error) {
	if before == nil || *before == "" {
		data, err := toml.Marshal(want)
		if err != nil {
			return nil, errTOML
		}
		text := string(data)
		return &text, nil
	}
	raw := strings.TrimPrefix(*before, "\ufeff")
	old := object{}
	if err := toml.Unmarshal([]byte(raw), &old); err != nil {
		return nil, errTOML
	}
	if reflect.DeepEqual(old, want) {
		return before, nil
	}
	ed := tomlEdits{source: raw, want: want, complete: map[string]bool{}, headers: map[string]int{}, eol: "\n"}
	if strings.Contains(raw, "\r\n") {
		ed.eol = "\r\n"
	}
	if err := ed.scan(old); err != nil {
		return nil, err
	}
	if err := ed.missing(want, nil, 0, 0); err != nil {
		return nil, err
	}

	sort.SliceStable(ed.changes, func(i, j int) bool {
		a, b := ed.changes[i], ed.changes[j]
		if a.start == b.start {
			return a.end < b.end
		}
		return a.start < b.start
	})
	pos := 0
	var b strings.Builder
	for _, ch := range ed.changes {
		if ch.start < pos || ch.end > len(raw) {
			return nil, errTOML
		}
		b.WriteString(raw[pos:ch.start])
		if ch.start == ch.end && ch.start == len(raw) && pos != ch.start && !strings.HasSuffix(raw, "\n") {
			b.WriteString(ed.eol)
		}
		b.WriteString(ch.replacement)
		pos = ch.end
	}
	b.WriteString(raw[pos:])
	b.WriteString(ed.extra.String())
	text := b.String()
	// Verify the entire resulting document independently before returning it.
	got := object{}
	if err := toml.Unmarshal([]byte(text), &got); err != nil {
		return nil, errTOML
	}
	if !reflect.DeepEqual(got, want) {
		// NaN compares unequal to itself. Compare canonical encodings in that case.
		a, e1 := toml.Marshal(got)
		z, e2 := toml.Marshal(want)
		if e1 != nil || e2 != nil || !bytes.Equal(a, z) {
			return nil, errTOML
		}
	}
	return &text, nil
}
