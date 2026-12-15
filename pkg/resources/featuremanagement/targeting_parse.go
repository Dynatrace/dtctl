package featuremanagement

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	sdkfm "github.com/Dynatrace/dtctl/sdk/api/featuremanagement"
)

// targetingKeyContextKey is the context key every evaluation carries. It is
// always a STRING, whether or not the project declares it as a context
// attribute.
const targetingKeyContextKey = "targetingKey"

// conditionOperators maps each --condition operator to the API's name. It is
// operatorSyntax read the other way.
var conditionOperators = func() map[string]string {
	m := make(map[string]string, len(operatorSyntax))
	for api, syntax := range operatorSyntax {
		m[syntax] = api
	}
	return m
}()

// operatorsByType lists the operators each value type supports, in --condition
// syntax. EXISTS and DOES_NOT_EXIST work on every type.
var operatorsByType = map[sdkfm.ConditionValueType][]string{
	sdkfm.ConditionValueTypeString:   {"=", "!=", "contains", "!contains", "starts-with", "ends-with", "empty", "!empty"},
	sdkfm.ConditionValueTypeNumber:   {"=", "!=", ">", ">=", "<", "<="},
	sdkfm.ConditionValueTypeSemver:   {"=", "!=", ">", ">=", "<", "<=", "^", "~"},
	sdkfm.ConditionValueTypeBoolean:  {"=", "!="},
	sdkfm.ConditionValueTypeDateTime: {"before", "after", "between"},
}

var anyTypeOperators = []string{"exists", "!exists"}

// valueCount is how many values an operator takes: -1 for one or more.
func valueCount(op string) int {
	switch op {
	case "empty", "!empty", "exists", "!exists":
		return 0
	case "between":
		return 2
	case ">", ">=", "<", "<=", "^", "~", "before", "after":
		return 1
	default:
		return -1
	}
}

// IsListOperator reports whether an operator takes a list of values, which
// --add-condition-values and --remove-condition-values can change one value
// at a time.
func IsListOperator(op string) bool { return valueCount(op) == -1 }

// ConditionExpr is a parsed --condition expression, before its values are
// typed.
type ConditionExpr struct {
	ContextKey string
	Operator   string // --condition syntax
	Values     []string
}

// conditionGrammar is the condition syntax, for error messages.
const conditionGrammar = "'<context-key> <operator> <values>'"

// ParseConditionExpr parses a condition:
//
//	condition = key [ws] op [ws] [values]
//	values    = value { "," value }
//	value     = bare | "quoted"
//
// Spaces around a symbolic operator (= != > >= < <= ^ ~) are optional, so
// 'country!=us' reads as 'country != us'; a word operator (contains, before,
// exists, ...) needs them, since it could otherwise be part of the key. A
// bare value has no comma or quote and is trimmed; a quoted value holds any
// text, with \" and \\ as escapes. ParseConditionExpr checks the operator
// and the number of values; the value type comes later, from the project's
// context attributes.
func ParseConditionExpr(s string) (ConditionExpr, error) {
	e, hasOp, err := tokenizeCondition(s)
	if err != nil {
		return ConditionExpr{}, err
	}
	if !hasOp {
		return ConditionExpr{}, fmt.Errorf("invalid condition %q: want %s", s, conditionGrammar)
	}
	if err := checkValueCount(s, e); err != nil {
		return ConditionExpr{}, err
	}
	return e, nil
}

// ParseConditionSelector parses what --remove-condition takes: '<key>' (every
// row on the key), '<key> <op>' (the rows with that operator) or
// '<key> <op> <values>' (the row with exactly those values), in the
// condition syntax.
func ParseConditionSelector(s string) (ConditionExpr, error) {
	e, _, err := tokenizeCondition(s)
	if err != nil {
		return ConditionExpr{}, err
	}
	if len(e.Values) > 0 {
		if err := checkValueCount(s, e); err != nil {
			return ConditionExpr{}, err
		}
	}
	return e, nil
}

func checkValueCount(s string, e ConditionExpr) error {
	switch n := valueCount(e.Operator); {
	case n == 0 && len(e.Values) > 0:
		return fmt.Errorf("invalid condition %q: %s takes no values", s, e.Operator)
	case n == -1 && len(e.Values) == 0:
		return fmt.Errorf("invalid condition %q: %s needs at least one value", s, e.Operator)
	case n > 0 && len(e.Values) != n:
		return fmt.Errorf("invalid condition %q: %s takes %d value(s), got %d", s, e.Operator, n, len(e.Values))
	}
	return nil
}

// symbolicOperators are the operators that need no spaces around them,
// longest first so 'a>=1' is not read as 'a > =1'.
var symbolicOperators = []string{"!=", ">=", "<=", "=", "<", ">", "^", "~"}

// operatorChars are the characters symbolic operators are made of. A key
// ends at the first of them.
const operatorChars = "=!<>^~"

func isSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' }

// tokenizeCondition splits a condition, or a selector, into its key, its
// operator (if any) and its values. hasOp is false when s is a key alone.
func tokenizeCondition(s string) (e ConditionExpr, hasOp bool, err error) {
	i, n := 0, len(s)
	skip := func() bool {
		start := i
		for i < n && isSpace(s[i]) {
			i++
		}
		return i > start
	}
	skip()
	start := i
	for i < n && !isSpace(s[i]) && !strings.ContainsRune(operatorChars, rune(s[i])) {
		i++
	}
	e.ContextKey = s[start:i]
	if e.ContextKey == "" {
		return e, false, fmt.Errorf("invalid condition %q: want %s", s, conditionGrammar)
	}
	spaced := skip()
	if i == n {
		return e, false, nil
	}

	switch {
	case s[i] == '!' && i+1 < n && isLetter(s[i+1]), s[i] != '!' && !strings.ContainsRune(operatorChars, rune(s[i])):
		// A word operator: it needs a space before it and after it.
		start := i
		for i < n && !isSpace(s[i]) {
			i++
		}
		e.Operator = s[start:i]
		if _, ok := conditionOperators[e.Operator]; !ok || isSymbolic(e.Operator) || !spaced {
			return e, false, unknownOperator(s, e.Operator)
		}
	default:
		start := i
		for i < n && strings.ContainsRune(operatorChars, rune(s[i])) {
			i++
		}
		run := s[start:i]
		for _, op := range symbolicOperators {
			if run == op {
				e.Operator = op
				break
			}
		}
		if e.Operator == "" {
			// '==', '=<', '=>': an operator dtctl does not know, rather than
			// a known one followed by a value.
			return e, false, unknownOperator(s, run)
		}
	}
	skip()
	if i < n {
		if e.Values, err = parseConditionValues(s, s[i:]); err != nil {
			return e, false, err
		}
	}
	return e, true, nil
}

func isSymbolic(op string) bool {
	for _, o := range symbolicOperators {
		if o == op {
			return true
		}
	}
	return false
}

func isLetter(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }

func unknownOperator(s, op string) error {
	return fmt.Errorf("invalid condition %q: unknown operator %q (one of %s; a word operator needs spaces around it)", s, op, strings.Join(sortedOperators(), " "))
}

// parseConditionValues splits the values part of a condition: comma-separated,
// each bare (no comma or quote, trimmed) or "quoted" (any text, with \" and
// \\ as escapes).
func parseConditionValues(s, rest string) ([]string, error) {
	var out []string
	i, n := 0, len(rest)
	for {
		for i < n && isSpace(rest[i]) {
			i++
		}
		if i < n && rest[i] == '"' {
			var b strings.Builder
			i++
			closed := false
			for i < n {
				c := rest[i]
				if c == '\\' {
					if i+1 >= n || (rest[i+1] != '"' && rest[i+1] != '\\') {
						return nil, fmt.Errorf("invalid condition %q: in a quoted value, a backslash escapes only \" and \\", s)
					}
					b.WriteByte(rest[i+1])
					i += 2
					continue
				}
				if c == '"' {
					closed = true
					i++
					break
				}
				b.WriteByte(c)
				i++
			}
			if !closed {
				return nil, fmt.Errorf("invalid condition %q: unterminated quoted value", s)
			}
			out = append(out, b.String())
			for i < n && isSpace(rest[i]) {
				i++
			}
			if i < n && rest[i] != ',' {
				return nil, fmt.Errorf("invalid condition %q: a quoted value must be followed by a comma or the end", s)
			}
		} else {
			start := i
			for i < n && rest[i] != ',' {
				if rest[i] == '"' {
					return nil, fmt.Errorf("invalid condition %q: a quote may only start a value; quote the whole value", s)
				}
				i++
			}
			v := strings.TrimSpace(rest[start:i])
			if v == "" {
				return nil, fmt.Errorf("invalid condition %q: empty value (quote it, \"\", to match an empty string)", s)
			}
			if andWord.MatchString(v) {
				return nil, andInValueError(s)
			}
			out = append(out, v)
		}
		if i >= n {
			return out, nil
		}
		i++ // the comma
	}
}

// andWord finds " and " between words: in a bare value it is almost always
// two conditions written as one.
var andWord = regexp.MustCompile(`(?i)\s+and\s+`)

// andInValueError refuses a bare value with " and " in it, which reads as
// two conditions in one --condition: 'country != us and targetingKey
// starts-with qa-' would otherwise match the country "us and targetingKey
// starts-with qa-".
func andInValueError(s string) error {
	loc := andWord.FindStringIndex(s)
	return fmt.Errorf("invalid condition %q: a value contains \" and \"; conditions are not joined with and: each one is its own --condition flag (--condition '%s' --condition '%s'). If \" and \" is part of the value, quote it",
		s, strings.TrimSpace(s[:loc[0]]), strings.TrimSpace(s[loc[1]:]))
}

// QuoteConditionValue writes a value the way the condition syntax reads it
// back: bare when it can be, quoted when it is empty, holds a comma, a quote
// or whitespace, so "us and ca" shows as one value and reads back as one.
func QuoteConditionValue(v string) string {
	// Any Unicode space counts, not just ASCII: a bare value is trimmed with
	// strings.TrimSpace on the way back in, which strips NBSP and friends.
	if v != "" && !strings.ContainsAny(v, ",\"") && !strings.ContainsFunc(v, unicode.IsSpace) {
		return v
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + r.Replace(v) + `"`
}

func sortedOperators() []string {
	ops := make([]string, 0, len(conditionOperators))
	for op := range conditionOperators {
		ops = append(ops, op)
	}
	sort.Strings(ops)
	return ops
}

// ContextKeyTypes maps a project's context keys to their value types.
type ContextKeyTypes map[string]sdkfm.ConditionValueType

// NewContextKeyTypes builds the map from a project's context attributes.
func NewContextKeyTypes(attrs []ContextAttribute) ContextKeyTypes {
	m := ContextKeyTypes{}
	for _, a := range attrs {
		m[a.ContextKey] = sdkfm.ConditionValueType(a.Type)
	}
	return m
}

// typeOf returns a context key's value type, or an error naming the fix when
// the project declares no such key.
func (t ContextKeyTypes) typeOf(projectKey, contextKey string) (sdkfm.ConditionValueType, error) {
	if vt, ok := t[contextKey]; ok {
		return vt, nil
	}
	if contextKey == targetingKeyContextKey {
		return sdkfm.ConditionValueTypeString, nil
	}
	return "", fmt.Errorf("context key %q is not a context attribute of project %q; list them with 'dtctl get fm context-attributes' or create one with 'dtctl create fm context-attribute'", contextKey, projectKey)
}

// TypedCondition turns a parsed expression into an API condition: it takes
// the value type from the context attribute, checks that the type supports
// the operator, and converts each value. now resolves relative DATE_TIME
// values.
func (t ContextKeyTypes) TypedCondition(projectKey string, e ConditionExpr, now time.Time) (TargetingCondition, error) {
	vt, err := t.typeOf(projectKey, e.ContextKey)
	if err != nil {
		return TargetingCondition{}, err
	}
	if !operatorSupported(vt, e.Operator) {
		return TargetingCondition{}, fmt.Errorf("operator %s does not apply to %s (a %s): use one of %s",
			e.Operator, e.ContextKey, vt, strings.Join(append(append([]string{}, operatorsByType[vt]...), anyTypeOperators...), " "))
	}
	c := TargetingCondition{ValueType: vt, ContextKey: e.ContextKey, Operator: conditionOperators[e.Operator]}
	for _, raw := range e.Values {
		v, err := typedValue(vt, raw, now)
		if err != nil {
			return TargetingCondition{}, fmt.Errorf("condition on %s: %w", e.ContextKey, err)
		}
		c.Values = append(c.Values, v)
	}
	return c, nil
}

func operatorSupported(vt sdkfm.ConditionValueType, op string) bool {
	for _, o := range anyTypeOperators {
		if o == op {
			return true
		}
	}
	ops, known := operatorsByType[vt]
	if !known {
		// A value type this dtctl doesn't know: let the server decide.
		return true
	}
	for _, o := range ops {
		if o == op {
			return true
		}
	}
	return false
}

func typedValue(vt sdkfm.ConditionValueType, raw string, now time.Time) (any, error) {
	switch vt {
	case sdkfm.ConditionValueTypeNumber:
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
			return nil, fmt.Errorf("%q is not a number", raw)
		}
		return f, nil
	case sdkfm.ConditionValueTypeBoolean:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("%q is not true or false", raw)
		}
		return b, nil
	case sdkfm.ConditionValueTypeDateTime:
		t, err := ParseTimeSpec(raw, now)
		if err != nil {
			return nil, err
		}
		return strconv.FormatInt(t.Unix(), 10), nil
	default:
		return raw, nil
	}
}

// conditionValueKey is how two condition values compare: by their printed
// form, so a JSON number read back equals the float a flag parsed.
func conditionValueKey(vt sdkfm.ConditionValueType, v any) string {
	return formatConditionValue(vt, v)
}

var offsetPattern = regexp.MustCompile(`^\+([0-9]+)(s|m|h|d|w|mo|y)$`)

// timestampLayouts are the zoned forms a rollout or DATE_TIME value accepts:
// minutes, seconds, or fractional seconds.
var timestampLayouts = []string{"2006-01-02T15:04Z07:00", time.RFC3339, time.RFC3339Nano}

// zonelessLayouts are recognized only to explain that a zone is required.
var zonelessLayouts = []string{"2006-01-02T15:04", "2006-01-02T15:04:05", "2006-01-02"}

// maxOffsetYears bounds a +N offset: a rollout step or a time condition
// further ahead than this is a typo.
const maxOffsetYears = 100

func offsetTooFarError(s string) error {
	return fmt.Errorf("invalid offset %q: more than %d years ahead", s, maxOffsetYears)
}

// addMonths adds calendar months, keeping the day of the month when the
// target month has it and taking its last day when it does not: Jan 31 plus a
// month is Feb 28 (or 29), not Mar 3 as time.AddDate would make it.
func addMonths(t time.Time, n int) time.Time {
	y, m, d := t.Date()
	first := time.Date(y, m+time.Month(n), 1, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), t.Location())
	if last := first.AddDate(0, 1, -1).Day(); d > last {
		d = last
	}
	return first.AddDate(0, 0, d-1)
}

// ParseTimeSpec reads a point in time: a timestamp with an explicit zone,
// Unix seconds, `now`, or an offset from now (+30m, +2h, +1d, +2w, +1mo,
// +1y; a day is 24 hours, m is minutes, and mo and y are calendar months
// and years). A timestamp without a zone is an error rather than being read in
// the machine's local time, and 13 or more digits are taken to be
// milliseconds by mistake.
func ParseTimeSpec(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "now" {
		return now.UTC(), nil
	}
	if m := offsetPattern.FindStringSubmatch(s); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid offset %q", s)
		}
		switch m[2] {
		case "mo":
			if n > maxOffsetYears*12 {
				return time.Time{}, offsetTooFarError(s)
			}
			return addMonths(now.UTC(), n), nil
		case "y":
			if n > maxOffsetYears {
				return time.Time{}, offsetTooFarError(s)
			}
			return addMonths(now.UTC(), 12*n), nil
		}
		unit := map[string]time.Duration{"s": time.Second, "m": time.Minute, "h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour}[m[2]]
		// Checked before multiplying: a Duration wraps past ~292 years,
		// which would turn a typo into a time in the past.
		if int64(n) > int64(maxOffsetYears*366*24*time.Hour/unit) {
			return time.Time{}, offsetTooFarError(s)
		}
		return now.UTC().Add(time.Duration(n) * unit), nil
	}
	if isDigits(s) {
		if len(s) >= 13 {
			return time.Time{}, fmt.Errorf("time %q looks like milliseconds; divide by 1000 for Unix seconds", s)
		}
		secs, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid Unix seconds %q", s)
		}
		return time.Unix(secs, 0).UTC(), nil
	}
	for _, layout := range timestampLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	for _, layout := range zonelessLayouts {
		if _, err := time.Parse(layout, s); err == nil {
			return time.Time{}, fmt.Errorf("time %q has no zone: add Z for UTC (%sZ) or an offset like +01:00", s, s)
		}
	}
	return time.Time{}, fmt.Errorf("invalid time %q: want a timestamp with a zone (2026-12-01T09:00Z), Unix seconds, now, or an offset like +30m, +2h, +1d, +2w, +1mo, +1y", s)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ErrVariantSplit refuses a rule that splits its requests between
// variants. The API's model has room for a split, but the service rejects
// one (INVALID_SERVE), so dtctl refuses it before sending anything.
var ErrVariantSplit = errors.New("variant splits aren't supported by the service yet")

// ParseServe reads --variant: the one variant a rule serves, at 100%. It
// must be one of the feature's variants. `<variant>=100` is accepted too; a
// split across several variants is refused with ErrVariantSplit.
func ParseServe(s string, variants []Variant) ([]VariantDistribution, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, fmt.Errorf("--variant must not be empty")
	}
	if strings.Contains(s, ",") {
		return nil, fmt.Errorf("invalid --variant %q: %w; serve one variant, and use --rollout to release it gradually", s, ErrVariantSplit)
	}
	k := s
	if key, pct, ok := strings.Cut(s, "="); ok {
		k = strings.TrimSpace(key)
		p, err := parsePercent(pct)
		if err != nil {
			return nil, fmt.Errorf("invalid --variant %q: %w", s, err)
		}
		if k == "" || p != 100 {
			return nil, fmt.Errorf("invalid --variant %q: %w; serve one variant, and use --rollout to release it gradually", s, ErrVariantSplit)
		}
	}
	if len(variants) > 0 && variantIndex(variants, k) < 0 {
		keys := make([]string, len(variants))
		for i, v := range variants {
			keys[i] = v.Key
		}
		return nil, fmt.Errorf("unknown variant %q: the feature's variants are %s", k, strings.Join(keys, ", "))
	}
	return []VariantDistribution{{VariantKey: k, Percentage: 100}}, nil
}

// CheckServe refuses a serve the service rejects: a split across several
// variants, or one variant at less than 100%.
func CheckServe(serve []VariantDistribution) error {
	if len(serve) > 1 || (len(serve) == 1 && serve[0].Percentage != 100) {
		return ErrVariantSplit
	}
	return nil
}

func parsePercent(s string) (float64, error) {
	p, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(s), "%"), 64)
	if err != nil || math.IsNaN(p) || p < 0 || p > 100 {
		return 0, fmt.Errorf("percentage %q must be a number from 0 to 100", s)
	}
	return p, nil
}

// ParseRollout reads --rollout steps, each <time>=<percent>[,linear]. now
// resolves `now` and offsets, once for the whole invocation. Steps must be in
// time order.
func ParseRollout(specs []string, now time.Time) (*Rollout, error) {
	r := &Rollout{}
	for _, spec := range specs {
		when, rest, ok := strings.Cut(strings.TrimSpace(spec), "=")
		if !ok {
			return nil, fmt.Errorf("invalid --rollout %q: want <time>=<percent>[,linear]", spec)
		}
		pct, transition, hasTransition := strings.Cut(rest, ",")
		t, err := ParseTimeSpec(when, now)
		if err != nil {
			return nil, fmt.Errorf("invalid --rollout %q: %w", spec, err)
		}
		p, err := parsePercent(pct)
		if err != nil {
			return nil, fmt.Errorf("invalid --rollout %q: %w", spec, err)
		}
		step := RolloutStep{EffectiveTime: t, Percentage: p}
		if hasTransition {
			switch strings.ToLower(strings.TrimSpace(transition)) {
			case "linear":
				step.Transition = sdkfm.RolloutTransitionLinear
			case "step":
			default:
				return nil, fmt.Errorf("invalid --rollout %q: transition %q must be linear or step", spec, transition)
			}
		}
		if n := len(r.Steps); n > 0 && !t.After(r.Steps[n-1].EffectiveTime) {
			return nil, fmt.Errorf("invalid --rollout %q: steps must be in time order, each after the one before", spec)
		}
		r.Steps = append(r.Steps, step)
	}
	return r, nil
}

// ResolveRulePosition finds the rule a <rule> argument names and returns its
// 0-based index: a 1-based position, as get and describe number the rules, or
// a rule id, full or a unique prefix. A plain number is always a position,
// never an id prefix.
func ResolveRulePosition(rules []TargetingRule, s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("the rule must not be empty: pass a position from 1 or a rule id")
	}
	if isDigits(s) {
		n, err := strconv.Atoi(s)
		switch {
		case len(rules) == 0:
			return 0, fmt.Errorf("position %s is out of range: the stage has no rules; 'dtctl create fm feature-targeting-rule' adds one", s)
		case err != nil || n < 1 || n > len(rules):
			// A plain number is always a position, but an all-digit rule id
			// prefix looks like one; say so rather than only "out of range".
			for _, r := range rules {
				if strings.HasPrefix(r.ID, s) {
					return 0, fmt.Errorf("position %s is out of range: positions run 1..%d; %q looks like the start of rule id %s..., so pass more of the id (or the full id)",
						s, len(rules), s, ShortRuleID(r.ID))
				}
			}
			return 0, fmt.Errorf("position %s is out of range: positions are 1 to %d", s, len(rules))
		}
		return n - 1, nil
	}
	var matches []int
	lower := strings.ToLower(s)
	for i, r := range rules {
		if strings.HasPrefix(strings.ToLower(r.ID), lower) {
			matches = append(matches, i)
		}
	}
	switch len(matches) {
	case 0:
		return 0, fmt.Errorf("no rule has id %q (pass a position from 1 or a rule id from 'dtctl get fm feature-targeting')", s)
	case 1:
		return matches[0], nil
	default:
		ids := make([]string, len(matches))
		for i, m := range matches {
			ids[i] = rules[m].ID
		}
		return 0, fmt.Errorf("rule id prefix %q is ambiguous: it matches %s", s, strings.Join(ids, ", "))
	}
}

// checkInsertPosition checks a 1-based position a new or moved rule goes
// to. last is the highest allowed: one past the end for create, the last
// rule for a move.
func checkInsertPosition(flag string, n, last int) error {
	if n < 1 || n > last {
		return fmt.Errorf("%s %d is out of range: positions are 1 to %d", flag, n, last)
	}
	return nil
}
