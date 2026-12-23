package main

import (
	"reflect"
	"testing"
)

func TestParseHostsConfig(t *testing.T) {
	data := "# fleet nest config\n" +
		"[host1] # inline comment on header\n" +
		"nest = [\"incus\", \"docker\",] # inline comment on value\n" +
		"\n" +
		"[host2]\n" +
		"nest = ['pct']\n" +
		"\n" +
		"[host3]\n" +
		"nest = []\n"
	cfg, err := parseHostsConfig(data)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !reflect.DeepEqual(cfg["host1"], []string{"incus", "docker"}) {
		t.Fatalf("host1 nest = %#v, want [incus docker]", cfg["host1"])
	}
	if !reflect.DeepEqual(cfg["host2"], []string{"pct"}) {
		t.Fatalf("host2 nest = %#v, want [pct]", cfg["host2"])
	}
	b, ok := cfg["host3"]
	if !ok || len(b) != 0 {
		t.Fatalf("host3 must be present with an empty nest; got %#v ok=%v", b, ok)
	}

	// Lookup with user@ and FQDN falls back cleanly to short stanza name.
	for _, targetHost := range []string{"host1", "root@host1", "host1.fritz.box", "root@host1.fritz.box"} {
		got, found := lookupHostNest(cfg, targetHost)
		if !found || !reflect.DeepEqual(got, []string{"incus", "docker"}) {
			t.Fatalf("lookupHostNest(%q) = (%#v, %v), want ([incus docker], true)", targetHost, got, found)
		}
	}

	// Malformed configs must return an error instead of silently misrouting.
	for _, bad := range []string{
		"nest = [\"incus\"]\n",
		"[unclosed\nnest = [\"incus\"]\n",
		"[]\nnest = [\"incus\"]\n",
		"[h]\nunknown = [\"incus\"]\n",
		"[h]\nnest = \"incus\"\n",
		"[h]\nnest = [\"incus]\n",
		"[h]\nnot-a-kv-line\n",
	} {
		if _, err := parseHostsConfig(bad); err == nil {
			t.Fatalf("expected error for malformed hosts.toml:\n%s", bad)
		}
	}
}
