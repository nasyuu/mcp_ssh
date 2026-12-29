package alias_test

import (
	"testing"

	"mssh/internal/alias"
)

func TestResolveShortcuts(t *testing.T) {
	cases := []struct {
		args []string
		kind alias.Kind
		host string
		user string
		port int
		jump []string
		cmd  string
	}{
		{[]string{"node-a"}, alias.Connect, "node-a", "", 0, nil, ""},
		{[]string{"ops@10.0.0.5"}, alias.Connect, "10.0.0.5", "ops", 0, nil, ""},
		{[]string{"node-a", "pwd"}, alias.Exec, "node-a", "", 0, nil, "pwd"},
		{[]string{"node-a", "ls", "-la"}, alias.Exec, "node-a", "", 0, nil, "ls -la"},
		{[]string{"node-a", "echo", "hi there"}, alias.Exec, "node-a", "", 0, nil, "echo 'hi there'"},
		{[]string{"-J", "bastion", "ops@node-a", "-l", "root", "-p", "2222", "uptime"}, alias.Exec, "node-a", "root", 2222, []string{"bastion"}, "uptime"},
		{[]string{"--jump=j1,j2", "node-a"}, alias.Connect, "node-a", "", 0, []string{"j1", "j2"}, ""},
		{[]string{"node-a", "--", "-x"}, alias.Exec, "node-a", "", 0, nil, "-x"},
	}
	for _, tc := range cases {
		sc, err := alias.Resolve(tc.args)
		if err != nil {
			t.Errorf("%v: %v", tc.args, err)
			continue
		}
		if sc == nil || sc.Kind != tc.kind || sc.Target != tc.host || sc.User != tc.user || sc.Port != tc.port || sc.Command != tc.cmd {
			t.Errorf("%v => %+v", tc.args, sc)
			continue
		}
		if len(sc.Jump) != len(tc.jump) {
			t.Errorf("%v jump=%v want %v", tc.args, sc.Jump, tc.jump)
		}
		for i := range tc.jump {
			if sc.Jump[i] != tc.jump[i] {
				t.Errorf("%v jump=%v want %v", tc.args, sc.Jump, tc.jump)
			}
		}
	}
}

func TestResolveLeavesBuiltinsAndErrors(t *testing.T) {
	for _, args := range [][]string{{}, {"version"}, {"connect", "connect"}, {"--data-dir", "x"}} {
		sc, err := alias.Resolve(args)
		if err != nil || sc != nil {
			t.Errorf("%v: got %+v %v", args, sc, err)
		}
	}
	if _, err := alias.Resolve([]string{"node-a", "-J"}); err == nil {
		t.Error("missing jump value must fail")
	}
	if _, err := alias.Resolve([]string{"node-a", "-p", "99999"}); err == nil {
		t.Error("invalid port must fail")
	}
	if _, err := alias.Resolve([]string{"node-a", "-z"}); err == nil {
		t.Error("unknown option must fail")
	}
}
