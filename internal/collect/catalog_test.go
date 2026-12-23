package collect

import (
	"reflect"
	"testing"
)

func TestCatalogScopes(t *testing.T) {
	got := mergeCatalogs([]ModelSpec{
		{Provider: "P", ID: "shared", Efforts: []string{"high", "high", "invalid level"}, Fast: true},
		{Provider: "Q", ID: "shared", Efforts: []string{"high"}},
		{Provider: "P", ID: "ignore@example.test"},
	}, []ModelSpec{
		{Provider: "P", ID: "shared", Efforts: []string{"low"}},
		{Provider: "P", ID: "shared", Efforts: []string{"high", "max"}, Fast: true},
	})
	want := []ModelSpec{
		{Provider: "P", ID: "shared", Efforts: []string{"high", "max"}, Fast: true},
		{Provider: "Q", ID: "shared", Efforts: []string{"high"}},
		{Provider: "P", ID: "shared", Efforts: []string{"low"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected models or crossed capabilities: %+v", got)
	}
}
