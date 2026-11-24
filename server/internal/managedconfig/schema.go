// Package managedconfig validates the Android managed-configuration wire contract.
package managedconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	MaxDepth    = 8
	MaxFields   = 256
	MaxPackages = 32
	MaxBody     = 512 << 10
)

type Field struct {
	Key      string   `json:"key"`
	Title    string   `json:"title"`
	Type     string   `json:"type"`
	Choices  []string `json:"choices,omitempty"`
	Children []Field  `json:"children,omitempty"`
}

type Schema struct {
	Package string  `json:"package"`
	Fields  []Field `json:"fields"`
}

func ValidateSnapshot(schemas []Schema) error {
	if schemas == nil || len(schemas) > MaxPackages {
		return fmt.Errorf("schemas must be an array with at most %d packages", MaxPackages)
	}
	seen := make(map[string]bool, len(schemas))
	for _, s := range schemas {
		if !ValidPackage(s.Package) || seen[s.Package] || len(s.Fields) == 0 {
			return fmt.Errorf("invalid or duplicate schema package")
		}
		seen[s.Package] = true
		if _, err := Revision(s.Fields); err != nil {
			return err
		}
	}
	return nil
}

var packageShape = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)

func ValidPackage(s string) bool { return len(s) <= 200 && packageShape.MatchString(s) }

func validText(s string, limit int) bool {
	return len(s) <= limit && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

// Revision hashes only validation metadata. Each string is prefixed with its UTF-8 byte
// length and a colon; counts are decimal followed by a colon. Fields and choices are
// sorted by UTF-8 byte order. The agent must use this same canonical encoding.
func Revision(fields []Field) (string, error) {
	h := sha256.New()
	token(h, "managed-config-v1")
	count := 0
	if err := hashFields(h, fields, 1, &count); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func token(h hash.Hash, s string) { fmt.Fprintf(h, "%d:%s", len(s), s) }

func hashFields(h hash.Hash, fields []Field, depth int, total *int) error {
	if len(fields) > MaxFields-*total || (depth > MaxDepth && len(fields) > 0) {
		return fmt.Errorf("schema exceeds field or depth limit")
	}
	*total += len(fields)
	fields = slices.Clone(fields)
	slices.SortFunc(fields, func(a, b Field) int { return strings.Compare(a.Key, b.Key) })
	fmt.Fprintf(h, "%d:", len(fields))
	for i, f := range fields {
		if f.Key == "" || !validText(f.Key, 200) || !validText(f.Title, 512) || (i > 0 && fields[i-1].Key == f.Key) {
			return fmt.Errorf("invalid or duplicate schema key")
		}
		switch f.Type {
		case "bool", "integer", "string", "choice", "multi_select", "bundle", "bundle_array":
		default:
			return fmt.Errorf("unsupported schema type")
		}
		selectable := f.Type == "choice" || f.Type == "multi_select"
		if (selectable && len(f.Choices) == 0) || (!selectable && len(f.Choices) > 0) || len(f.Choices) > 100 {
			return fmt.Errorf("invalid schema choices")
		}
		nested := f.Type == "bundle" || f.Type == "bundle_array"
		if !nested && len(f.Children) > 0 {
			return fmt.Errorf("unexpected nested schema")
		}
		token(h, f.Key)
		token(h, f.Type)
		choices := slices.Clone(f.Choices)
		slices.Sort(choices)
		fmt.Fprintf(h, "%d:", len(choices))
		for j, c := range choices {
			if !validText(c, 512) || (j > 0 && choices[j-1] == c) {
				return fmt.Errorf("invalid or duplicate schema choice")
			}
			token(h, c)
		}
		if err := hashFields(h, f.Children, depth+1, total); err != nil {
			return err
		}
	}
	return nil
}
