package managedconfig

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"

	"github.com/cendoryx/cendoryx/server/internal/ids"
)

type Rule struct {
	Package      string          `json:"package"`
	DeviceID     string          `json:"schema_device_id"`
	Revision     string          `json:"schema_revision"`
	Restrictions json.RawMessage `json:"restrictions"`
}

var revisionShape = regexp.MustCompile(`^[0-9a-f]{64}$`)

func ParseRule(raw json.RawMessage) (Rule, error) {
	var r Rule
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, fmt.Errorf("invalid managed_config rule")
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return r, fmt.Errorf("invalid managed_config rule")
	}
	b := bytes.TrimSpace(r.Restrictions)
	if !ValidPackage(r.Package) || !ids.IsUUID(r.DeviceID) || !revisionShape.MatchString(r.Revision) || len(b) == 0 || b[0] != '{' {
		return r, fmt.Errorf("managed_config requires a package, schema device, revision and restrictions object")
	}
	return r, nil
}

func ValidateRestrictions(fields []Field, raw json.RawMessage) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return fmt.Errorf("invalid restrictions JSON")
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("invalid restrictions JSON")
	}
	left := MaxFields
	return validateObject(fields, value, 1, &left)
}

func validateObject(fields []Field, value any, depth int, left *int) error {
	obj, ok := value.(map[string]any)
	if !ok || depth > MaxDepth || len(obj) > *left {
		return fmt.Errorf("invalid restrictions object or limit exceeded")
	}
	*left -= len(obj)
	for k, v := range obj {
		i := slices.IndexFunc(fields, func(f Field) bool { return f.Key == k })
		if i < 0 {
			return fmt.Errorf("unknown restriction %q", k)
		}
		f := fields[i]
		valid := false
		switch f.Type {
		case "bool":
			_, valid = v.(bool)
		case "integer":
			if n, ok := v.(json.Number); ok {
				_, err := strconv.ParseInt(string(n), 10, 32)
				valid = err == nil
			}
		case "string":
			s, ok := v.(string)
			valid = ok && validText(s, 8192)
		case "choice":
			s, ok := v.(string)
			valid = ok && slices.Contains(f.Choices, s)
		case "bundle":
			if err := validateObject(f.Children, v, depth+1, left); err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
			valid = true
		case "bundle_array", "multi_select":
			a, ok := v.([]any)
			if !ok || len(a) > *left {
				break
			}
			*left -= len(a)
			valid = true
			for _, item := range a {
				if f.Type == "bundle_array" {
					if err := validateObject(f.Children, item, depth+1, left); err != nil {
						return fmt.Errorf("%s: %w", k, err)
					}
				} else if s, ok := item.(string); !ok || !slices.Contains(f.Choices, s) {
					valid = false
					break
				}
			}
		}
		if !valid {
			return fmt.Errorf("invalid value for restriction %q (%s)", k, f.Type)
		}
	}
	return nil
}
