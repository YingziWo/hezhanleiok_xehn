package main

import "testing"

func TestShortVersionUsesSingleLeadingV(t *testing.T) {
	previous := version
	defer func() { version = previous }()
	cases := []struct {
		raw  string
		want string
	}{
		{raw: "v2.0.0-resources-r3-test", want: "v2.0.0-resources-r3-test"},
		{raw: "2.0.0-resources-r3-test", want: "v2.0.0-resources-r3-test"},
	}
	for _, tc := range cases {
		version = tc.raw
		if got := shortVersion(); got != tc.want {
			t.Fatalf("version=%q 时 shortVersion=%q，期望 %q", tc.raw, got, tc.want)
		}
	}
}
