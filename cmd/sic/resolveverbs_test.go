package main

import (
	"reflect"
	"testing"
)

func TestResolveVerbs(t *testing.T) {
	got, err := resolveVerbs([]string{"app", "db"}, []string{"incus", "docker"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	want := []string{"incus exec app --", "docker exec -i db"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolveVerbs = %#v, want %#v", got, want)
	}

	if v, err := resolveVerbs(nil, []string{"incus"}); err != nil || len(v) != 0 {
		t.Fatalf("zero hops must yield zero verbs, no error; got %#v err %v", v, err)
	}

	if _, err := resolveVerbs([]string{"a", "b"}, []string{"incus"}); err == nil {
		t.Fatal("more hops than the host's nest depth must be an error")
	}

	if _, err := resolveVerbs([]string{"x"}, []string{"bogus"}); err == nil {
		t.Fatal("an unknown runtime must propagate verbFor's error")
	}

	if _, err := resolveVerbs([]string{"", "db"}, []string{"pct", "docker"}); err == nil {
		t.Fatal("empty hop segment must be rejected")
	}
}
