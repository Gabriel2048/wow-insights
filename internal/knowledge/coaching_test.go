package knowledge

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// A fact that becomes advice is worth nothing without its reason: the page
// prints it, and nothing downstream is allowed to make one up. So a spec with
// coaching facts has a whole sentence behind each of them.
func TestEveryCoachingFactSaysWhy(t *testing.T) {
	for _, k := range specs {
		c := k.Coaching
		if !c.Authored() {
			continue
		}
		spec := k.Spec.Spec + " " + k.Spec.Class
		why := map[string]string{}
		if c.First.BelowHealth > 0 {
			why["the first use"] = c.First.Why
		}
		for _, r := range c.Ready {
			why[r.Name] = r.Why
		}
		for _, s := range c.Save {
			why["saving "+s.Name] = s.Why
		}
		if len(c.Potions.Any) > 0 {
			why["the potion"] = c.Potions.Why
		}
		for fact, reason := range why {
			if !strings.HasSuffix(reason, ".") || len(strings.Fields(reason)) < 5 {
				t.Errorf("%s: %s is advised with no sentence a player can read (%q)", spec, fact, reason)
			}
		}
		if c.Cooldown.Lasts <= 0 {
			t.Errorf("%s: %s has no length, so nothing can be said to fall inside it", spec, c.Cooldown.Name)
		}
		if c.ShowsHealth.ID == 0 || len(c.ShowsTarget) == 0 {
			t.Errorf("%s: no spell shows the boss's health or the target, so a plan could not say either", spec)
		}
	}
}

func TestASpecNobodyWroteFactsForSaysSo(t *testing.T) {
	if (Knowledge{}).Coaching.Authored() {
		t.Error("the zero value claims to have coaching facts")
	}
}

// A kill read under one set of facts must not be served for another. This
// changes every value in the coaching facts in turn, found by reflection, so a
// field added later and left out of the digest fails here by its name.
func TestEveryCoachingFactIsInTheVersion(t *testing.T) {
	fire := func() Knowledge {
		// Lookup shares its slices with the table, so the copy is deep.
		k, _ := Lookup(SpecID{Class: "Mage", Spec: "Fire"})
		k.Coaching = deepCopy(reflect.ValueOf(k.Coaching)).Interface().(Coaching)
		return k
	}
	was := fire().Version()
	facts := fire()
	count := len(leaves(reflect.ValueOf(&facts.Coaching).Elem(), "Coaching"))
	if count < 20 {
		t.Fatalf("only %d facts were found to change; the walk is missing some", count)
	}
	for i := range count {
		k := fire()
		leaf := leaves(reflect.ValueOf(&k.Coaching).Elem(), "Coaching")[i]
		leaf.change()
		if k.Version() == was {
			t.Errorf("changing %s did not change the version; a cached kill would go stale silently", leaf.path)
		}
	}
}

// leaf is one value inside the coaching facts and a way to change it.
type leaf struct {
	path   string
	change func()
}

func leaves(v reflect.Value, path string) []leaf {
	var out []leaf
	switch v.Kind() {
	case reflect.Struct:
		for i := range v.NumField() {
			out = append(out, leaves(v.Field(i), path+"."+v.Type().Field(i).Name)...)
		}
	case reflect.Slice:
		for i := range v.Len() {
			out = append(out, leaves(v.Index(i), fmt.Sprintf("%s[%d]", path, i))...)
		}
	case reflect.String:
		out = append(out, leaf{path, func() { v.SetString(v.String() + "!") }})
	case reflect.Int, reflect.Int64:
		out = append(out, leaf{path, func() { v.SetInt(v.Int() + 1) }})
	case reflect.Float64:
		out = append(out, leaf{path, func() { v.SetFloat(v.Float() + 1) }})
	default:
		panic("a coaching fact of a kind this test cannot change: " + path)
	}
	return out
}

func deepCopy(v reflect.Value) reflect.Value {
	out := reflect.New(v.Type()).Elem()
	switch v.Kind() {
	case reflect.Struct:
		for i := range v.NumField() {
			out.Field(i).Set(deepCopy(v.Field(i)))
		}
	case reflect.Slice:
		out.Set(reflect.MakeSlice(v.Type(), v.Len(), v.Len()))
		for i := range v.Len() {
			out.Index(i).Set(deepCopy(v.Index(i)))
		}
	default:
		out.Set(v)
	}
	return out
}
