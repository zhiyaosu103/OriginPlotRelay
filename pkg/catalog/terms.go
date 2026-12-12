package catalog

import (
	"sort"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

type Synonym struct {
	Language  string `json:"language"`
	Alias     string `json:"alias"`
	Canonical string `json:"canonical_term"`
}

type replacement struct {
	alias   []rune
	targets []string
}

func lex(text string) string {
	text = cases.Fold().String(norm.NFKC.String(text))
	return strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}), " ")
}

func replacements(synonyms []Synonym) []replacement {
	groups := make(map[string][]string)
	for _, synonym := range synonyms {
		key := lex(synonym.Alias)
		groups[key] = append(groups[key], lex(synonym.Canonical))
	}
	out := make([]replacement, 0, len(groups))
	for alias, targets := range groups {
		if alias != "" {
			sort.Strings(targets)
			out = append(out, replacement{[]rune(alias), targets})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].alias) != len(out[j].alias) {
			return len(out[i].alias) > len(out[j].alias)
		}
		return string(out[i].alias) < string(out[j].alias)
	})
	return out
}

func normalize(text string, dictionary []replacement) string {
	runes := []rune(lex(text))
	var result strings.Builder
	for index := 0; index < len(runes); {
		matched := false
		for _, item := range dictionary {
			end := index + len(item.alias)
			if end > len(runes) ||
				index > 0 && isASCIIWord(runes[index-1]) && isASCIIWord(item.alias[0]) ||
				end < len(runes) && isASCIIWord(runes[end]) && isASCIIWord(item.alias[len(item.alias)-1]) {
				continue
			}
			if string(runes[index:end]) != string(item.alias) {
				continue
			}
			result.WriteByte(' ')
			result.WriteString(strings.Join(item.targets, " "))
			result.WriteByte(' ')
			index = end
			matched = true
			break
		}
		if !matched {
			result.WriteRune(runes[index])
			index++
		}
	}
	return strings.Join(strings.Fields(result.String()), " ")
}

func isASCIIWord(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
}

func matchExpression(text string, dictionary []replacement) string {
	terms := strings.Fields(normalize(text, dictionary))
	seen := make(map[string]bool)
	expression := make([]string, 0, len(terms))
	for _, term := range terms {
		switch term {
		case "a", "an", "and", "as", "at", "by", "for", "from", "in", "of", "on", "or",
			"the", "to", "with":
			continue
		}
		if !seen[term] {
			seen[term] = true
			expression = append(expression, `"`+term+`"`)
		}
	}
	return strings.Join(expression, " OR ")
}
