package main

import "testing"

func TestEncode(t *testing.T) {
	for in, want := range map[string]string{"a_b": "a%5Fb", "x:y": "x%3Ay", "50%": "50%25", "%5F": "%255F", "münchen ~": "münchen ~"} {
		if got := enc(in); got != want {
			t.Errorf("enc(%q)=%q want %q", in, got, want)
		}
	}
}

func TestSeed(t *testing.T) {
	if got := seed(1797465600000); got != 302400000000 {
		t.Fatalf("seed=%d", got)
	}
	if seed(fkEpochMS) != 0 || seed(fkEpochMS-1) != -10 {
		t.Fatal("epoch edge")
	}
}

func TestParseVersion(t *testing.T) {
	for s, ok := range map[string]bool{"0": true, "-5": true, "9223372036854775807": true, "9223372036854775808": false,
		"1.0": false, "007": false, "+1": false, "-0": false, "": false, "1748000000000.2002": false} {
		if _, got := parseVersion(s); got != ok {
			t.Errorf("parseVersion(%q)=%v want %v", s, got, ok)
		}
	}
}

func TestCompositeDigest(t *testing.T) {
	c := "fk2:profile_:tenv_prod:v1:tuser_42:v302400000000"
	if digest(c) != "a9d145d7d7bb65dceacf46a44aeaca73" {
		t.Fatal("digest")
	}
}
