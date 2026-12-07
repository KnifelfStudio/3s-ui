package rules

import (
	"slices"
	"testing"
)

func TestCatalogMatchesDefaultTable(t *testing.T) {
	byName := map[string]CatalogItem{}
	for _, c := range Catalog() {
		byName[c.Name] = c
	}
	for _, e := range Table() {
		if e.Type != "RULE-SET" {
			continue
		}
		c, ok := byName[e.Value]
		if !ok {
			t.Errorf("%s is in Table() but not in Catalog()", e.Value)
		} else if c.Target != e.Target {
			t.Errorf("%s: catalog target %q, table target %q", e.Value, c.Target, e.Target)
		}
	}
}

func TestCatalogCoversKnownSets(t *testing.T) {
	var names []string
	for _, c := range Catalog() {
		names = append(names, c.Name)
		if b, ok := LoyalsoldierBehavior(c.Name); !ok || b != c.Behavior {
			t.Errorf("%s: LoyalsoldierBehavior = %q %v, catalog %q", c.Name, b, ok, c.Behavior)
		}
		if (c.Name == "gfw" || c.Name == "tld-not-cn") && c.Target != Proxy {
			t.Errorf("%s target = %q, want proxy", c.Name, c.Target)
		}
	}
	want := []string{"applications", "private", "reject", "icloud", "apple", "google", "proxy", "direct", "gfw", "tld-not-cn", "lancidr", "cncidr", "telegramcidr"}
	if !slices.Equal(names, want) {
		t.Errorf("catalog names = %v, want %v", names, want)
	}
}

func TestCatalogIsACopy(t *testing.T) {
	c := Catalog()
	c[0].Name = "changed"
	if Catalog()[0].Name == "changed" {
		t.Error("Catalog shares storage between calls")
	}
}
