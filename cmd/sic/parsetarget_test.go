package main

import (
	"reflect"
	"testing"
)

func TestParseTarget(t *testing.T) {
	cases := []struct {
		in   string
		host string
		hops []string
	}{
		{"host1", "host1", nil},
		{"host1/app", "host1", []string{"app"}},
		{"host1/app/db", "host1", []string{"app", "db"}},
		{"host1/", "host1", []string{""}},
		{"host1//db", "host1", []string{"", "db"}},
	}
	for _, tc := range cases {
		host, hops := parseTarget(tc.in)
		if host != tc.host || !reflect.DeepEqual(hops, tc.hops) {
			t.Fatalf("parseTarget(%q) = (%q, %#v), want (%q, %#v)", tc.in, host, hops, tc.host, tc.hops)
		}
	}
}
