package channelrule

import (
	"errors"
	"strconv"
	"strings"
)

// The pinned Python parser exposes its parsed operators via its DEBUG tree, not a public node type.
// Inspect operators, not pattern text: escaped braces and punctuation in a character class are literals.
type node struct {
	op       string
	args     []string
	children []*node
}

func validateTree(dump string) error {
	root := new(node)
	stack := []*node{root}
	for line := range strings.SplitSeq(dump, "\n") {
		s := strings.TrimLeft(line, " ")
		if s == "" {
			continue
		}
		depth := (len(line) - len(s)) / 2
		if depth >= len(stack) {
			return errors.New("invalid pattern tree")
		}
		f := strings.Fields(s)
		n := &node{op: f[0], args: f[1:]}
		parent := stack[depth]
		parent.children = append(parent.children, n)
		stack = append(stack[:depth+1], n)
	}
	if err := safe(root.children, 0, false); err != nil {
		return err
	}
	_, err := width(root.children, map[string]span{})
	return err
}
func repeated(n *node) bool { return n.op == "MIN_REPEAT" || n.op == "MAX_REPEAT" }
func many(n *node) bool     { return n.args[1] != "0" && n.args[1] != "1" }
func containsRepeat(ns []*node) bool {
	for _, n := range ns {
		switch n.op {
		case "MAX_REPEAT", "MIN_REPEAT":
			if many(n) || containsRepeat(n.children) {
				return true
			}
		case "SUBPATTERN", "BRANCH", "OR":
			if containsRepeat(n.children) {
				return true
			}
		}
	}
	return false
}
func delimiter(ns []*node) bool {
	for _, n := range ns {
		switch n.op {
		case "LITERAL", "NOT_LITERAL", "IN":
			return true
		case "SUBPATTERN":
			if !containsRepeat(n.children) {
				w, _ := width(n.children, map[string]span{})
				if w.min > 0 {
					return true
				}
			}
		}
	}
	return false
}
func safe(ns []*node, depth int, inside bool) error {
	if depth > 12 {
		return errors.New("channel pattern nesting exceeds 12")
	}
	for _, n := range ns {
		switch {
		case repeated(n):
			lo, _ := strconv.Atoi(n.args[0])
			hi, _ := strconv.Atoi(n.args[1])
			if lo > 256 || hi > 256 {
				return errors.New("channel pattern repetition exceeds 256")
			}
			if many(n) && containsRepeat(n.children) && !delimiter(n.children) {
				return errors.New("nested repeating quantifier without fixed delimiter")
			}
			if err := safe(n.children, depth+1, inside || many(n)); err != nil {
				return err
			}
		case n.op == "GROUPREF" && inside:
			return errors.New("backreference inside repeat")
		case n.op == "SUBPATTERN" || n.op == "BRANCH" || n.op == "OR":
			if err := safe(n.children, depth+1, inside); err != nil {
				return err
			}
		}
	}
	return nil
}

type span struct{ min, max int64 }

const huge int64 = 1 << 32

func mul(a, b int64) int64 {
	if a == 0 || b == 0 {
		return 0
	}
	if a >= huge/b {
		return huge
	}
	return a * b
}
func width(ns []*node, groups map[string]span) (span, error) {
	var total span
	for i := 0; i < len(ns); i++ {
		n := ns[i]
		var w span
		var err error
		switch n.op {
		case "AT", "FAILURE":
		case "ANY", "LITERAL", "NOT_LITERAL", "IN":
			w = span{1, 1}
		case "GROUPREF":
			w = groups[n.args[0]]
		case "SUBPATTERN", "ATOMIC_GROUP":
			w, err = width(n.children, groups)
			if n.op == "SUBPATTERN" {
				groups[n.args[0]] = w
			}
		case "ASSERT", "ASSERT_NOT":
			var inner span
			inner, err = width(n.children, groups)
			if n.args[0] == "-1" && (inner.min != inner.max || inner.max >= huge) {
				return span{}, errors.New("lookbehind must have fixed width")
			}
		case "MAX_REPEAT", "MIN_REPEAT", "POSSESSIVE_REPEAT":
			w, err = width(n.children, groups)
			a, _ := strconv.ParseInt(n.args[0], 10, 64)
			b := huge
			if n.args[1] != "MAXREPEAT" {
				b, _ = strconv.ParseInt(n.args[1], 10, 64)
			}
			w = span{mul(w.min, a), mul(w.max, b)}
		case "BRANCH", "GROUPREF_EXISTS":
			w, err = width(n.children, groups)
			if n.op == "GROUPREF_EXISTS" && (i+1 >= len(ns) || ns[i+1].op != "ELSE") {
				w.min = 0
			}
			for err == nil && i+1 < len(ns) && (ns[i+1].op == "OR" || ns[i+1].op == "ELSE") {
				i++
				var alt span
				alt, err = width(ns[i].children, groups)
				w = span{min(w.min, alt.min), max(w.max, alt.max)}
			}
		default:
			return span{}, errors.New("unrecognized channel pattern operator")
		}
		if err != nil {
			return span{}, err
		}
		total = span{min(huge, total.min+w.min), min(huge, total.max+w.max)}
	}
	return total, nil
}
