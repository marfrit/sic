package main

import "testing"

func TestVerbFor(t *testing.T) {
	cases := []struct {
		runtime, name, want string
	}{
		{"incus", "app", "incus exec app --"},
		{"docker", "db", "docker exec -i db"},
		{"pct", "107", "pct exec 107 --"},
	}
	for _, tc := range cases {
		got, err := verbFor(tc.runtime, tc.name)
		if err != nil {
			t.Fatalf("verbFor(%q,%q) unexpected err: %v", tc.runtime, tc.name, err)
		}
		if got != tc.want {
			t.Fatalf("verbFor(%q,%q) = %q, want %q", tc.runtime, tc.name, got, tc.want)
		}
	}
	if _, err := verbFor("bogus", "x"); err == nil {
		t.Fatal("verbFor with an unknown runtime must return an error")
	}
	for _, bad := range []string{"", "-v", "--flag", "a b", "a\tb"} {
		if _, err := verbFor("incus", bad); err == nil {
			t.Fatalf("verbFor with invalid hop name %q must return an error", bad)
		}
	}
}
