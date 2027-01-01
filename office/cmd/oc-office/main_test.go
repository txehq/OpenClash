//go:build linux

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRequest(t *testing.T) {
	for args, want := range map[string]string{
		"engineers":                 "GET /v1/engineers null",
		"show e1":                   "GET /v1/engineers/e1 null",
		"show ../log":               "GET /v1/engineers/..%2Flog null",
		"stop e1":                   "POST /v1/engineers/e1/stop null",
		"follow e1 on":              "PUT /v1/engineers/e1/follow {\"follow\":true}",
		"delete e1 Alex":            "DELETE /v1/engineers/e1 {\"confirm_name\":\"Alex\"}",
		"op o1":                     "GET /v1/ops/o1 null",
		"add Alex alex@example.com": `POST /v1/engineers {"email":"alex@example.com","follow":false,"name":"Alex","subscription":"{\"rev\":1}"}`,
		"company-rules set":         `PUT /v1/company-rules {"rev":1}`,
		"":                          "wrong", "stop": "wrong", "stop e1 e2": "wrong", "follow e1 maybe": "wrong", "nonsense e1": "wrong",
		"add Alex alex@example.com https": "wrong",
	} {
		method, path, body, err := request(strings.Fields(args), strings.NewReader("{\"rev\":1}\n"))
		b, _ := json.Marshal(body)
		got := method + " " + path + " " + string(b)
		if err != nil {
			got = "wrong"
		}
		if got != want {
			t.Errorf("%q: %s, want %s", args, got, want)
		}
	}
	if _, _, _, err := request([]string{"add", "A", "a@example.com"}, strings.NewReader("")); err == nil {
		t.Error("no link was given")
	}
}
