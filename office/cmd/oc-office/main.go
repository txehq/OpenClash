//go:build linux

// oc-office is the administrator's command. It talks to oc-officed over the admin socket.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

const usage = `usage: oc-office [-run dir] [-wait] <command>

  engineers                        list
  show <id>
  add <name> <email> [follow] [no-wifi]
                                   the subscription link is read from standard input; no-wifi
                                   is for wired or tagged devices only
  stop|start|suspend|resume|reload|retry <id>
  follow <id> on|off
  subscription <id>                another link, read from standard input; kept only if it works
  wifi-password <id>               show it; this works once for each password, or as long as it has
                                   to be entered in Omada by hand
  wifi-password <id> replace       make a new one
  wifi-done <id> <step>            what "show" lists as wifi_step was done by hand in Omada
  delete-preview <id>
  delete <id> <name>               the name confirms it
  reload-all
  control-state
  control-profile                  the control instance's link, read from standard input
  control                          groups and choices of the control instance
  select <group> <node>            choose on the control instance
  company-rules [set]              "set" reads {"rev","rules"} from standard input
  office-access [set]              the same
  preflight                        what keeps the office network from being used
  preflight --offline              the same without the daemon, such as before it is turned on
  ops                              what runs, and the last of each kind that concerns everyone
  op <id>
  log                              the last 90 days

Answers are JSON. With -wait, a command that starts an operation waits for its end, but
not for a person: the state "waiting" means that "show" lists something to do in Omada.
Exit status: 0 done or waiting, 1 refused or failed, 2 wrong usage.
`

func main() {
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	run := flag.String("run", "/var/run/oc-office", "directory of the sockets")
	wait := flag.Bool("wait", false, "wait for the operation")
	flag.Parse()
	if slices.Equal(flag.Args(), []string{"preflight", "--offline"}) {
		os.Exit(offline())
	}
	method, path, body, err := request(flag.Args(), os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "oc-office:", err)
		flag.Usage()
		os.Exit(2)
	}
	os.Exit(call(*run, method, path, body, *wait))
}

// offline lets the daemon's program do the check: it knows which parts it has.
func offline() int {
	self, err := os.Executable()
	if err == nil {
		daemon := filepath.Join(filepath.Dir(self), "oc-officed")
		err = syscall.Exec(daemon, []string{daemon, "-preflight"}, os.Environ())
	}
	fmt.Fprintln(os.Stderr, "oc-office:", err)
	return 1
}

// request turns the arguments into an API call.
func request(args []string, stdin io.Reader) (method, path string, body any, err error) {
	wrong := fmt.Errorf("unknown command or wrong number of arguments")
	if len(args) == 0 {
		return "", "", nil, wrong
	}
	cmd, args := args[0], args[1:]
	input := func(what string) ([]byte, error) {
		b, err := io.ReadAll(io.LimitReader(stdin, 1<<20))
		if b = bytes.TrimSpace(b); err == nil && len(b) == 0 {
			err = fmt.Errorf("%s is read from standard input, and there is none", what)
		}
		return b, err
	}
	plain := map[string]string{"engineers": "GET /v1/engineers", "reload-all": "POST /v1/reload-all",
		"control-state": "GET /v1/control", "control": "GET /v1/control/selections", "company-rules": "GET /v1/company-rules",
		"office-access": "GET /v1/office-access", "preflight": "GET /v1/preflight", "ops": "GET /v1/ops", "log": "GET /v1/log"}
	if p, ok := plain[cmd]; ok && len(args) == 0 {
		method, path, _ = strings.Cut(p, " ")
		return method, path, nil, nil
	}
	id := ""
	if len(args) > 0 {
		id = "/v1/engineers/" + url.PathEscape(args[0])
	}
	switch {
	case cmd == "show" && len(args) == 1:
		return "GET", id, nil, nil
	case cmd == "delete-preview" && len(args) == 1:
		return "GET", id + "/delete-preview", nil, nil
	case cmd == "op" && len(args) == 1:
		return "GET", "/v1/ops/" + url.PathEscape(args[0]), nil, nil
	case strings.Contains(" stop start suspend resume reload retry ", " "+cmd+" ") && len(args) == 1:
		return "POST", id + "/" + cmd, nil, nil
	case cmd == "follow" && len(args) == 2 && (args[1] == "on" || args[1] == "off"):
		return "PUT", id + "/follow", map[string]any{"follow": args[1] == "on"}, nil
	case cmd == "subscription" && len(args) == 1:
		link, err := input("the subscription link")
		return "PUT", id + "/subscription", map[string]any{"subscription": string(link)}, err
	case cmd == "control-profile" && len(args) == 0:
		link, err := input("the subscription link")
		return "PUT", "/v1/control/profile", map[string]any{"subscription": string(link)}, err
	case cmd == "wifi-password" && len(args) == 1:
		return "POST", id + "/wifi-password/show", nil, nil
	case cmd == "wifi-password" && len(args) == 2 && args[1] == "replace":
		return "POST", id + "/wifi-password/replace", nil, nil
	case cmd == "wifi-done" && len(args) == 2:
		return "POST", id + "/wifi-step/confirm", map[string]any{"step": args[1]}, nil
	case cmd == "delete" && len(args) == 2:
		return "DELETE", id, map[string]any{"confirm_name": args[1]}, nil
	case cmd == "select" && len(args) == 2:
		return "PUT", "/v1/control/selections", map[string]any{"group": args[0], "node": args[1]}, nil
	case cmd == "add" && len(args) >= 2:
		for i, o := range args[2:] {
			if o != "follow" && o != "no-wifi" || slices.Contains(args[2:][:i], o) {
				return "", "", nil, wrong
			}
		}
		link, err := input("the subscription link")
		return "POST", "/v1/engineers", map[string]any{"name": args[0], "email": args[1],
			"subscription": string(link), "follow": slices.Contains(args[2:], "follow"), "wifi": !slices.Contains(args[2:], "no-wifi")}, err
	case (cmd == "company-rules" || cmd == "office-access") && len(args) == 1 && args[0] == "set":
		b, err := input("the new list")
		return "PUT", "/v1/" + cmd, json.RawMessage(b), err
	}
	return "", "", nil, wrong
}

func call(run, method, path string, body any, wait bool) int {
	client := &http.Client{Timeout: 5 * time.Minute, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(run, "admin.sock"))
		}}}
	do := func(method, path string, body any) (int, []byte, error) {
		var in io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				return 0, nil, fmt.Errorf("the input is not JSON")
			}
			in = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, "http://oc-office"+path, in)
		if err != nil {
			return 0, nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil, fmt.Errorf("oc-officed does not answer (is the office network turned on?): %w", err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		return resp.StatusCode, b, err
	}
	status, b, err := do(method, path, body)
	var started struct{ Op, State string }
	if err == nil && wait && status == http.StatusAccepted && json.Unmarshal(b, &started) == nil {
		for id := started.Op; ; time.Sleep(300 * time.Millisecond) {
			if status, b, err = do("GET", "/v1/ops/"+id, nil); err != nil || status != http.StatusOK {
				break
			}
			if err = json.Unmarshal(b, &started); err != nil || started.State != "running" {
				break
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "oc-office:", err)
		return 1
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, b, "", "  ") == nil {
		b = pretty.Bytes()
	}
	fmt.Println(strings.TrimSpace(string(b)))
	if status >= 300 || started.State == "failed" || started.State == "blocked" {
		return 1
	}
	return 0
}
