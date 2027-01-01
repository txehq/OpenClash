//go:build linux

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRequest(t *testing.T) {
	for args, want := range map[string]string{
		"engineers":                          "GET /v1/engineers null",
		"show e1":                            "GET /v1/engineers/e1 null",
		"show ../log":                        "GET /v1/engineers/..%2Flog null",
		"stop e1":                            "POST /v1/engineers/e1/stop null",
		"follow e1 on":                       "PUT /v1/engineers/e1/follow {\"follow\":true}",
		"delete e1 Alex":                     "DELETE /v1/engineers/e1 {\"confirm_name\":\"Alex\"}",
		"op o1":                              "GET /v1/ops/o1 null",
		"add Alex alex@example.com":          `POST /v1/engineers {"email":"alex@example.com","follow":false,"name":"Alex","subscription":"{\"rev\":1}","wifi":true}`,
		"add A a@example.com no-wifi follow": `POST /v1/engineers {"email":"a@example.com","follow":true,"name":"A","subscription":"{\"rev\":1}","wifi":false}`,
		"add A a@example.com follow follow":  "wrong", "wifi-done e1": "wrong",
		"wifi-done e1 3-add":       `POST /v1/engineers/e1/wifi-step/confirm {"step":"3-add"}`,
		"subscription e1":          `PUT /v1/engineers/e1/subscription {"subscription":"{\"rev\":1}"}`,
		"control-profile":          `PUT /v1/control/profile {"subscription":"{\"rev\":1}"}`,
		"control-state":            "GET /v1/control null",
		"wifi-password e1":         "POST /v1/engineers/e1/wifi-password/show null",
		"wifi-password e1 replace": "POST /v1/engineers/e1/wifi-password/replace null",
		"wifi-password e1 x":       "wrong", "subscription e1 https": "wrong",
		"company-rules set": `PUT /v1/company-rules {"rev":1}`,
		"":                  "wrong", "stop": "wrong", "stop e1 e2": "wrong", "follow e1 maybe": "wrong", "nonsense e1": "wrong",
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
