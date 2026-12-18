package format

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Key order across JSON <-> YAML conversion.
//
// Decoding into map[string]interface{} and re-encoding sorts every object's
// keys. That is lossy for documents: Notebooks derives table column order from
// the key order of a stored result, so 'get -o yaml' / 'edit' (YAML) followed by
// 'apply' reordered the columns (#804). The helpers here keep the order as
// written while leaving value semantics to the existing decoders.

// OrderedYAMLNodeFromJSON converts JSON to a YAML node tree whose mappings keep
// the JSON key order. Numbers keep their JSON token (no float64 rounding);
// every other scalar is encoded by yaml.v3 exactly as the decoded Go value
// would be, so quoting and string styles are unchanged.
//
// Input is held to json.Unmarshal's rules first: it enforces the 10,000-level
// nesting limit (the token walk below does not and recurses per level), and
// rejects trailing data with the same error messages as before.
func OrderedYAMLNodeFromJSON(data []byte) (*yaml.Node, error) {
	var raw json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	node, err := yamlNodeFromJSONTokens(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("unexpected data after top-level JSON value")
	}
	return node, nil
}

func yamlNodeFromJSONTokens(dec *json.Decoder) (*yaml.Node, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			// A repeated key keeps its first position and its last value, as
			// json.Unmarshal does; emitting it twice would produce YAML that
			// yaml.Unmarshal rejects.
			index := map[string]int{}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, fmt.Errorf("invalid JSON object key %v", keyTok)
				}
				keyNode, err := scalarNode(key)
				if err != nil {
					return nil, err
				}
				value, err := yamlNodeFromJSONTokens(dec)
				if err != nil {
					return nil, err
				}
				if i, dup := index[key]; dup {
					node.Content[i+1] = value
					continue
				}
				index[key] = len(node.Content)
				node.Content = append(node.Content, keyNode, value)
			}
			if _, err := dec.Token(); err != nil { // '}'
				return nil, err
			}
			return node, nil
		case '[':
			node := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			for dec.More() {
				item, err := yamlNodeFromJSONTokens(dec)
				if err != nil {
					return nil, err
				}
				node.Content = append(node.Content, item)
			}
			if _, err := dec.Token(); err != nil { // ']'
				return nil, err
			}
			return node, nil
		}
		return nil, fmt.Errorf("unexpected JSON delimiter %q", t)
	case json.Number:
		return exactNumbers(t).(*yaml.Node), nil
	default: // string, bool, nil
		return scalarNode(t)
	}
}

func scalarNode(v any) (*yaml.Node, error) {
	var n yaml.Node
	if err := n.Encode(v); err != nil {
		return nil, err
	}
	return &n, nil
}

// orderedJSONFromYAML marshals value (the result of yaml.Unmarshal into an
// interface{}) as JSON, writing each object's keys in the order node (the same
// document parsed into a yaml.Node) lists them. Values come from value alone,
// so merge keys, aliases, tags and duplicate-key errors behave exactly as
// yaml.Unmarshal decided; node only supplies the order. Keys the node walk
// cannot place are appended in sorted order, so nothing is ever dropped.
func orderedJSONFromYAML(buf *bytes.Buffer, value any, node *yaml.Node) error {
	node = resolveYAMLNode(node)
	switch v := value.(type) {
	case map[string]any:
		if node == nil || node.Kind != yaml.MappingNode {
			break
		}
		keys, children := yamlMappingOrder(node, nil)
		seen := make(map[string]bool, len(v))
		ordered := make([]string, 0, len(v))
		for _, k := range keys {
			if _, ok := v[k]; ok && !seen[k] {
				seen[k] = true
				ordered = append(ordered, k)
			}
		}
		var rest []string
		for k := range v {
			if !seen[k] {
				rest = append(rest, k)
			}
		}
		sort.Strings(rest)
		ordered = append(ordered, rest...)

		buf.WriteByte('{')
		for i, k := range ordered {
			if i > 0 {
				buf.WriteByte(',')
			}
			rawKey, err := json.Marshal(k)
			if err != nil {
				return err
			}
			buf.Write(rawKey)
			buf.WriteByte(':')
			if err := orderedJSONFromYAML(buf, v[k], children[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	case []any:
		if node == nil || node.Kind != yaml.SequenceNode || len(node.Content) != len(v) {
			break
		}
		buf.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := orderedJSONFromYAML(buf, item, node.Content[i]); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	case float64:
		if tok, ok := exactYAMLNumber(v, node); ok {
			buf.WriteString(tok)
			return nil
		}
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	buf.Write(raw)
	return nil
}

// resolveYAMLNode unwraps document and alias nodes.
func resolveYAMLNode(n *yaml.Node) *yaml.Node {
	for i := 0; n != nil && i < 100; i++ {
		switch {
		case n.Kind == yaml.DocumentNode && len(n.Content) == 1:
			n = n.Content[0]
		case n.Kind == yaml.AliasNode:
			n = n.Alias
		default:
			return n
		}
	}
	return n
}

// yamlMappingOrder lists a mapping's keys in document order, expanding merge
// keys ("<<") in place, and returns the node holding each key's value (an
// explicit key wins over a merged one). visiting guards against alias cycles.
func yamlMappingOrder(m *yaml.Node, visiting map[*yaml.Node]bool) ([]string, map[string]*yaml.Node) {
	if visiting == nil {
		visiting = map[*yaml.Node]bool{}
	}
	visiting[m] = true
	defer delete(visiting, m)

	var keys []string
	children := map[string]*yaml.Node{}
	explicit := map[string]bool{}
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, val := m.Content[i], m.Content[i+1]
		if k.Kind == yaml.ScalarNode && k.Value == "<<" && (k.Tag == "" || k.Tag == "!" || k.ShortTag() == "!!merge") {
			for _, src := range mergeSources(val) {
				if visiting[src] {
					continue
				}
				mk, mc := yamlMappingOrder(src, visiting)
				for _, key := range mk {
					keys = append(keys, key)
					if _, ok := children[key]; !ok {
						children[key] = mc[key]
					}
				}
			}
			continue
		}
		key := k.Value
		keys = append(keys, key)
		if !explicit[key] {
			explicit[key] = true
			children[key] = val
		}
	}
	return keys, children
}

func mergeSources(n *yaml.Node) []*yaml.Node {
	n = resolveYAMLNode(n)
	if n == nil {
		return nil
	}
	switch n.Kind {
	case yaml.MappingNode:
		return []*yaml.Node{n}
	case yaml.SequenceNode:
		var out []*yaml.Node
		for _, item := range n.Content {
			if r := resolveYAMLNode(item); r != nil && r.Kind == yaml.MappingNode {
				out = append(out, r)
			}
		}
		return out
	}
	return nil
}

// exactYAMLNumber returns the exact value of the YAML number token behind v as
// a JSON number when decoding it into a float64 lost precision: an integer
// beyond 64 bits (12345678901234567890123), or a literal that a float64 cannot
// hold (9007199254740993.0). Writing f instead would silently change the value
// that is applied. A token that is already a JSON number is kept as written;
// any other YAML spelling (+9007199254740993.0, 9_007_199_254_740_993.0,
// 9007199254740993.) is written as its exact value. A token that a float64
// holds exactly keeps the usual encoding (1.50 stays 1.5), and one with no
// exact value (.inf, .nan) keeps the decoded value.
func exactYAMLNumber(f float64, node *yaml.Node) (string, bool) {
	if node == nil || node.Kind != yaml.ScalarNode {
		return "", false
	}
	exact, ok := yamlNumberValue(node)
	if !ok {
		return "", false
	}
	decoded, ok := new(big.Rat).SetString(strconv.FormatFloat(f, 'g', -1, 64))
	if !ok || exact.Cmp(decoded) == 0 {
		return "", false
	}
	// Only a value that rounds to what yaml.v3 decoded is the same number.
	if rounded, _ := exact.Float64(); rounded != f {
		return "", false
	}
	if tok := node.Value; tok[0] != '+' && json.Valid([]byte(tok)) {
		return tok, true
	}
	return ExactDecimal(exact), true
}

// yamlNumberValue is the exact value of an !!int or !!float scalar. yaml.v3
// decodes one into a float64 only through its decimal float syntax (an
// integer that fits no 64-bit type, or a float), so a decimal reading with
// YAML's sign and digit-group underscores is the whole job.
func yamlNumberValue(node *yaml.Node) (*big.Rat, bool) {
	if tag := node.ShortTag(); tag != "!!int" && tag != "!!float" {
		return nil, false
	}
	tok := strings.ReplaceAll(strings.TrimPrefix(node.Value, "+"), "_", "")
	if tok == "" || strings.ContainsAny(tok, "xXoObB/") {
		return nil, false
	}
	return new(big.Rat).SetString(tok)
}

// ExactDecimal writes r, a value read from a decimal literal, as a JSON number
// with as many fraction digits as it needs and no more: one spelling per
// value, so 0.1, 0.10 and 1e-1 all come out as 0.1. A value no decimal
// literal yields (1/3) is rounded; callers pass only decimal values.
func ExactDecimal(r *big.Rat) string {
	if r.IsInt() {
		return r.Num().String()
	}
	// A decimal literal's denominator is 2^a·5^b; it needs max(a, b) digits.
	d := new(big.Int).Set(r.Denom())
	digits := 0
	two, five, zero := big.NewInt(2), big.NewInt(5), new(big.Int)
	for m := new(big.Int); ; digits++ {
		m.Mod(d, two)
		if m.Cmp(zero) != 0 {
			break
		}
		d.Quo(d, two)
	}
	fives := 0
	for m := new(big.Int); ; fives++ {
		m.Mod(d, five)
		if m.Cmp(zero) != 0 {
			break
		}
		d.Quo(d, five)
	}
	if fives > digits {
		digits = fives
	}
	return r.FloatString(digits)
}
