package app

import (
	"testing"

	"mssh/internal/policy"
	"mssh/internal/task"
)

func TestAnalyzeSpecClassifiesShellCommands(t *testing.T) {
	cases := []struct {
		name string
		spec task.Spec
		lvl  policy.ShellLevel
		priv policy.Privilege
		high bool
	}{
		{"plain read", task.Spec{Command: "ls -l /var/log"}, policy.L1, policy.NoPrivilege, false},
		{"pipeline of reads", task.Spec{Command: "cat app.log | grep ERROR | tail -n 20"}, policy.L2, policy.NoPrivilege, false},
		{"expansion makes L3", task.Spec{Command: "echo $HOME && ls $(pwd)"}, policy.L3, policy.NoPrivilege, false},
		{"sudo to root", task.Spec{Command: "sudo systemctl restart nginx"}, policy.L3, policy.PrivilegeRoot, false},
		{"sudo -u", task.Spec{Command: "sudo -u deploy whoami"}, policy.L3, policy.PrivilegeSudo, false},
		{"su to app user", task.Spec{Command: "su appuser -c 'whoami'"}, policy.L3, policy.PrivilegeSu, false},
		{"root shell", task.Spec{Command: "sudo -i"}, policy.L3, policy.PrivilegeRoot, false},
		{"critical risk", task.Spec{Command: "rm -rf /etc/nginx"}, policy.L3, policy.NoPrivilege, true},
		{"argv program", task.Spec{Argv: []string{"systemctl", "status", "nginx"}}, policy.L1, policy.NoPrivilege, false},
		{"argv sudo", task.Spec{Argv: []string{"sudo", "-u", "postgres", "psql"}}, policy.L2, policy.PrivilegeSudo, false},
		{"argv bare sudo", task.Spec{Argv: []string{"sudo", "-i"}}, policy.L1, policy.PrivilegeRoot, false},
		{"unparsable fails closed", task.Spec{Command: "if then fi"}, policy.L3, policy.NoPrivilege, true},
	}
	for _, c := range cases {
		got := analyzeSpec(c.spec)
		if got.Level != c.lvl || got.Priv != c.priv || got.HighRisk != c.high {
			t.Errorf("%s: got level=%s priv=%s high=%v, want %s/%s/%v", c.name, got.Level, got.Priv, got.HighRisk, c.lvl, c.priv, c.high)
		}
		if got.Summary == "" {
			t.Errorf("%s: empty summary", c.name)
		}
	}
}

func TestAnalyzeSpecMasksSecretsInSummary(t *testing.T) {
	got := analyzeSpec(task.Spec{Command: "mysql -u root -p'hunter2' -e 'select 1'"})
	if contains(got.Summary, "hunter2") {
		t.Fatalf("summary leaks the password: %q", got.Summary)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}
