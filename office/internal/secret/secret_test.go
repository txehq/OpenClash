package secret

import (
	"fmt"
	"strings"
	"testing"
)

func TestText(t *testing.T) {
	s := Text("hunter22")
	for _, out := range []string{fmt.Sprint(s), fmt.Sprintf("%q %v %+v %#v %x", s, s, s, s, s), s.String()} {
		if strings.Contains(out, "hunter22") || strings.Contains(out, "68756e74") {
			t.Error(out)
		}
	}
}

func TestScrub(t *testing.T) {
	link := Text("https://user:passw0rd@sub.example.net/feed/tok3n-Alpha?key=s3cretQuery")
	for _, in := range []string{
		`Get "https://user:passw0rd@sub.example.net/feed/tok3n-Alpha?key=s3cretQuery": EOF`,
		"GET /feed/tok3n-Alpha?key=s3cretQuery 404", "path /feed/tok3n-Alpha", "key s3cretQuery", "segment tok3n-Alpha",
		"bad password passw0rd", "https%3A%2F%2Fsub.example.net%2Ffeed%2Ftok3n-Alpha", "token eyJhbGciOi.eyJzdWIi.c2ln",
	} {
		out := Scrub(in, link)
		for _, s := range []string{"tok3n", "s3cret", "passw0rd", "example.net", "eyJ"} {
			if strings.Contains(out, s) {
				t.Errorf("%q leaves %q", in, out)
			}
		}
	}
	// what was put in is not searched again: the text cannot grow from round to round
	if out := Scrub("ssssss ok", "s", "e", "c"); len(out) > 6*len(Hidden)+3 {
		t.Errorf("it grew to %d bytes: %s", len(out), out)
	}
}
