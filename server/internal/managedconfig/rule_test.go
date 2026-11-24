package managedconfig

import "testing"

func TestValidateNestedRestrictions(t *testing.T) {
	fields := []Field{{Key: "rows", Type: "bundle_array", Children: []Field{{Key: "count", Type: "integer"}, {Key: "mode", Type: "choice", Choices: []string{"a", "b"}}}}, {Key: "flags", Type: "multi_select", Choices: []string{"x"}}}
	for _, raw := range []string{`{"rows":[{"count":3,"mode":"b"}],"flags":[]}`, `{"rows":[]}`, `{}`} {
		if err := ValidateRestrictions(fields, []byte(raw)); err != nil {
			t.Errorf("valid %s: %v", raw, err)
		}
	}
	for _, raw := range []string{`null`, `{"rows":null}`, `{"rows":[null]}`, `{"rows":[{"count":2147483648}]}`, `{"rows":[{"count":2.5}]}`, `{"rows":[{"mode":"c"}]}`, `{"flags":["y"]}`, `{"flags":[null]}`, `{"other":true}`} {
		if err := ValidateRestrictions(fields, []byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
