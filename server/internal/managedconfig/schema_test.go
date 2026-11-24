package managedconfig

import "testing"

func TestSchemaBoundsAndRevision(t *testing.T) {
	fields := []Field{{Key: "scanner", Type: "bundle", Children: []Field{{Key: "mode", Title: "Mode", Type: "choice", Choices: []string{"a", "b"}}}}}
	a, err := Revision(fields)
	if err != nil || len(a) != 64 {
		t.Fatalf("revision %q: %v", a, err)
	}
	fields[0].Children[0].Title = "Mode pemindai"
	b, err := Revision(fields)
	if err != nil || a != b {
		t.Fatal("display title changed revision")
	}
	fields[0].Children[0].Choices[0] = "c"
	b, err = Revision(fields)
	if err != nil || a == b {
		t.Fatal("choice change not detected")
	}
	for _, bad := range [][]Field{
		{{Key: "a", Type: "unknown"}},
		{{Key: "a", Type: "bool"}, {Key: "a", Type: "string"}},
		{{Key: "a", Type: "string", Children: []Field{{Key: "b", Type: "string"}}}},
	} {
		if _, err := Revision(bad); err == nil {
			t.Fatalf("invalid schema accepted: %+v", bad)
		}
	}
}
