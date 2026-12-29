package shellparse

import (
	"strings"
	"testing"
)

// TestCoverageShellparseClassifyBranches exercises every argument-sensitive
// checker in the risk tables through classify, covering both the deciding
// branches and the fallbacks to the table's base risk. All inputs are literal
// text; no command is ever executed.
func TestCoverageShellparseClassifyBranches(t *testing.T) {
	cases := []struct {
		name   string
		argv   []string
		risk   Risk
		reason string
	}{
		// checks.go: argument-sensitive command checkers.
		{"hostname", nil, RiskLow, ""},
		{"hostname", []string{"newname"}, RiskHigh, ReasonSystemChange},
		{"init", []string{"0"}, RiskCritical, ReasonPowerControl},
		{"init", []string{"6"}, RiskCritical, ReasonPowerControl},
		{"init", []string{"2"}, RiskHigh, ReasonSystemChange},
		{"init", nil, RiskHigh, ReasonSystemChange},
		{"crontab", []string{"-r"}, RiskCritical, ReasonDestructive},
		{"crontab", []string{"--remove"}, RiskCritical, ReasonDestructive},
		{"crontab", []string{"-l"}, RiskLow, ""},
		{"crontab", []string{"--list"}, RiskLow, ""},
		{"crontab", []string{"--list=all"}, RiskLow, ""},
		{"crontab", []string{"-u", "root", "-e"}, RiskMedium, ReasonFileMutation},
		{"date", []string{"-s", "2020-01-01"}, RiskHigh, ReasonSystemChange},
		{"date", []string{"--set=x"}, RiskHigh, ReasonSystemChange},
		{"date", nil, RiskLow, ""},
		{"kill", []string{"-l"}, RiskLow, ""},
		{"kill", []string{"--list"}, RiskLow, ""},
		{"kill", []string{"123"}, RiskHigh, ReasonProcessControl},
		{"kill", nil, RiskHigh, ReasonProcessControl},

		{"dnf", nil, RiskMedium, ReasonPackageManager},
		{"dnf", []string{"install", "pkg"}, RiskHigh, ReasonPackageManager},
		{"dnf", []string{"list"}, RiskLow, ""},
		{"dnf", []string{"bogus"}, RiskMedium, ReasonPackageManager},
		{"dnf", []string{"--repo", "r", "install"}, RiskHigh, ReasonPackageManager},
		{"yum", []string{"install"}, RiskHigh, ReasonPackageManager},

		{"ip", nil, RiskLow, ""},
		{"ip", []string{"show"}, RiskLow, ""},
		{"ip", []string{"addr"}, RiskLow, ""},
		{"ip", []string{"addr", "show"}, RiskLow, ""},
		{"ip", []string{"addr", "add", "10.0.0.1/24", "dev", "eth0"}, RiskHigh, ReasonSystemChange},
		{"ip", []string{"add", "x"}, RiskHigh, ReasonSystemChange},
		{"ip", []string{"-4", "addr"}, RiskLow, ""},
		{"ip", []string{"-f", "inet", "addr"}, RiskLow, ""},
		{"ip", []string{"-f", "inet", "route", "add", "x"}, RiskHigh, ReasonSystemChange},
		{"ip", []string{"link", "set", "eth0"}, RiskHigh, ReasonSystemChange},

		{"mount", nil, RiskLow, ""},
		{"mount", []string{"-l"}, RiskLow, ""},
		{"mount", []string{"--list"}, RiskLow, ""},
		{"mount", []string{"-l", "/mnt"}, RiskLow, ""},
		{"mount", []string{"/dev/sda1", "/mnt"}, RiskHigh, ReasonSystemChange},

		{"sysctl", nil, RiskLow, ""},
		{"sysctl", []string{"-w", "k=v"}, RiskHigh, ReasonSystemChange},
		{"sysctl", []string{"--write"}, RiskHigh, ReasonSystemChange},
		{"sysctl", []string{"--load"}, RiskHigh, ReasonSystemChange},
		{"sysctl", []string{"--system"}, RiskHigh, ReasonSystemChange},
		{"sysctl", []string{"kernel.x=1"}, RiskHigh, ReasonSystemChange},

		{"hostnamectl", nil, RiskLow, ""},
		{"hostnamectl", []string{"status"}, RiskLow, ""},
		{"hostnamectl", []string{"set-hostname", "x"}, RiskHigh, ReasonSystemChange},

		{"timedatectl", nil, RiskHigh, ReasonSystemChange},
		{"timedatectl", []string{"status"}, RiskLow, ""},
		{"timedatectl", []string{"list-timezones"}, RiskLow, ""},
		{"timedatectl", []string{"set-time", "x"}, RiskHigh, ReasonSystemChange},

		{"localectl", nil, RiskLow, ""},
		{"localectl", []string{"status"}, RiskLow, ""},
		{"localectl", []string{"list-locales"}, RiskLow, ""},
		{"localectl", []string{"list-keymaps"}, RiskLow, ""},
		{"localectl", []string{"set-locale", "x"}, RiskHigh, ReasonSystemChange},

		{"loginctl", nil, RiskHigh, ReasonSystemChange},
		{"loginctl", []string{"list-sessions"}, RiskLow, ""},
		{"loginctl", []string{"show"}, RiskLow, ""},
		{"loginctl", []string{"terminate-session", "1"}, RiskHigh, ReasonSystemChange},

		{"ifconfig", nil, RiskLow, ""},
		{"ifconfig", []string{"eth0"}, RiskHigh, ReasonSystemChange},
		{"route", nil, RiskLow, ""},
		{"route", []string{"add", "default"}, RiskHigh, ReasonSystemChange},

		{"iptables", []string{"-L"}, RiskLow, ""},
		{"iptables", []string{"-LS"}, RiskLow, ""},
		{"iptables", []string{"-A", "INPUT"}, RiskHigh, ReasonSystemChange},
		{"iptables", []string{"--append", "INPUT"}, RiskHigh, ReasonSystemChange},
		{"iptables", []string{"--flush"}, RiskHigh, ReasonSystemChange},
		{"iptables", []string{"-t", "nat"}, RiskHigh, ReasonSystemChange},
		{"ip6tables", []string{"-D", "INPUT"}, RiskHigh, ReasonSystemChange},

		{"nft", nil, RiskHigh, ReasonSystemChange},
		{"nft", []string{"list", "ruleset"}, RiskLow, ""},
		{"nft", []string{"describe", "x"}, RiskLow, ""},
		{"nft", []string{"add", "rule"}, RiskHigh, ReasonSystemChange},
		{"nft", []string{"--file", "/tmp/rules"}, RiskHigh, ReasonSystemChange},

		{"ufw", nil, RiskHigh, ReasonSystemChange},
		{"ufw", []string{"status"}, RiskLow, ""},
		{"ufw", []string{"show", "raw"}, RiskLow, ""},
		{"ufw", []string{"version"}, RiskLow, ""},
		{"ufw", []string{"enable"}, RiskHigh, ReasonSystemChange},

		{"firewall-cmd", nil, RiskHigh, ReasonSystemChange},
		{"firewall-cmd", []string{"--list-all"}, RiskLow, ""},
		{"firewall-cmd", []string{"--get-zones"}, RiskLow, ""},
		{"firewall-cmd", []string{"--query-x"}, RiskLow, ""},
		{"firewall-cmd", []string{"--info-x"}, RiskLow, ""},
		{"firewall-cmd", []string{"--state"}, RiskLow, ""},
		{"firewall-cmd", []string{"--version"}, RiskLow, ""},
		{"firewall-cmd", []string{"--help"}, RiskLow, ""},
		{"firewall-cmd", []string{"--add-port=80/tcp"}, RiskHigh, ReasonSystemChange},

		{"npm", nil, RiskMedium, ReasonPackageManager},
		{"npm", []string{"install"}, RiskHigh, ReasonPackageManager},
		{"npm", []string{"ls"}, RiskLow, ""},
		{"npm", []string{"bogus"}, RiskMedium, ReasonPackageManager},
		{"npm", []string{"--prefix", "/x", "ls"}, RiskLow, ""},
		{"npm", []string{"--prefix=/x", "ls"}, RiskLow, ""},
		{"npm", []string{"-p", "/x", "ls"}, RiskLow, ""},
		{"npm", []string{"-p/x", "ls"}, RiskLow, ""},
		{"npm", []string{"--prefix"}, RiskMedium, ReasonPackageManager},
		{"yarn", []string{"install"}, RiskHigh, ReasonPackageManager},

		{"pip", nil, RiskMedium, ReasonPackageManager},
		{"pip", []string{"install"}, RiskHigh, ReasonPackageManager},
		{"pip", []string{"list"}, RiskLow, ""},
		{"pip", []string{"bogus"}, RiskMedium, ReasonPackageManager},
		{"pip", []string{"-r", "req.txt", "install"}, RiskHigh, ReasonPackageManager},
		{"pip", []string{"--requirement", "req.txt", "install"}, RiskHigh, ReasonPackageManager},
		{"pip", []string{"-c", "req.txt", "install"}, RiskHigh, ReasonPackageManager},

		{"gem", nil, RiskMedium, ReasonPackageManager},
		{"gem", []string{"install"}, RiskHigh, ReasonPackageManager},
		{"gem", []string{"list"}, RiskLow, ""},
		{"gem", []string{"bogus"}, RiskMedium, ReasonPackageManager},

		{"cargo", nil, RiskMedium, ReasonPackageManager},
		{"cargo", []string{"build"}, RiskHigh, ReasonPackageManager},
		{"cargo", []string{"search"}, RiskLow, ""},
		{"cargo", []string{"bogus"}, RiskMedium, ReasonPackageManager},

		{"go", nil, RiskMedium, ReasonBuild},
		{"go", []string{"build"}, RiskHigh, ReasonInterpreter},
		{"go", []string{"version"}, RiskLow, ""},
		{"go", []string{"bogus"}, RiskMedium, ReasonBuild},
		{"go", []string{"-C", "dir", "build"}, RiskHigh, ReasonInterpreter},
		{"go", []string{"-o", "out", "build"}, RiskHigh, ReasonInterpreter},

		{"zypper", nil, RiskMedium, ReasonPackageManager},
		{"zypper", []string{"install"}, RiskHigh, ReasonPackageManager},
		{"zypper", []string{"search"}, RiskLow, ""},
		{"zypper", []string{"bogus"}, RiskMedium, ReasonPackageManager},
		{"zypper", []string{"--root", "/", "install"}, RiskHigh, ReasonPackageManager},
		{"zypper", []string{"-r", "/", "install"}, RiskHigh, ReasonPackageManager},

		{"pacman", nil, RiskMedium, ReasonPackageManager},
		{"pacman", []string{"-S", "pkg"}, RiskHigh, ReasonPackageManager},
		{"pacman", []string{"-Q", "pkg"}, RiskLow, ""},
		{"pacman", []string{"--sync"}, RiskHigh, ReasonPackageManager},
		{"pacman", []string{"--query"}, RiskLow, ""},
		{"pacman", []string{"--bogus"}, RiskMedium, ReasonPackageManager},

		{"apk", nil, RiskMedium, ReasonPackageManager},
		{"apk", []string{"add", "pkg"}, RiskHigh, ReasonPackageManager},
		{"apk", []string{"cache", "clean"}, RiskHigh, ReasonPackageManager},
		{"apk", []string{"cache", "sync"}, RiskHigh, ReasonPackageManager},
		{"apk", []string{"version"}, RiskLow, ""},
		{"apk", []string{"stats"}, RiskLow, ""},
		{"apk", []string{"audit"}, RiskLow, ""},
		{"apk", []string{"info", "pkg"}, RiskLow, ""},
		{"apk", []string{"bogus"}, RiskMedium, ReasonPackageManager},

		{"brew", nil, RiskMedium, ReasonPackageManager},
		{"brew", []string{"install"}, RiskHigh, ReasonPackageManager},
		{"brew", []string{"list"}, RiskLow, ""},
		{"brew", []string{"bogus"}, RiskMedium, ReasonPackageManager},

		{"snap", nil, RiskMedium, ReasonPackageManager},
		{"snap", []string{"install"}, RiskHigh, ReasonPackageManager},
		{"snap", []string{"list"}, RiskLow, ""},
		{"snap", []string{"bogus"}, RiskMedium, ReasonPackageManager},

		{"rpm", nil, RiskMedium, ReasonPackageManager},
		{"rpm", []string{"-i", "pkg"}, RiskHigh, ReasonPackageManager},
		{"rpm", []string{"-q", "pkg"}, RiskLow, ""},
		{"rpm", []string{"--install"}, RiskHigh, ReasonPackageManager},
		{"rpm", []string{"--query"}, RiskLow, ""},
		{"rpm", []string{"--bogus"}, RiskMedium, ReasonPackageManager},

		// tables.go: argument-sensitive rules.
		{"rm", nil, RiskMedium, ReasonFileMutation},
		{"rm", []string{"-f", "/tmp/x"}, RiskMedium, ReasonFileMutation},
		{"rm", []string{"-rf", "/"}, RiskCritical, ReasonDestructive},
		{"rm", []string{"-rf", "/var/log"}, RiskCritical, ReasonDestructive},
		{"rm", []string{"-rf", "/var"}, RiskCritical, ReasonDestructive},
		{"rm", []string{"-rf", "/var/tmp/x"}, RiskMedium, ReasonFileMutation},
		{"rm", []string{"~"}, RiskCritical, ReasonDestructive},
		{"rm", []string{"/*"}, RiskCritical, ReasonDestructive},
		{"rm", []string{"~/x"}, RiskCritical, ReasonDestructive},

		{"cp", []string{"src", "/tmp/dst"}, RiskMedium, ReasonFileMutation},
		{"cp", []string{"src", "/etc/hosts"}, RiskHigh, ReasonSystemConfig},
		{"cp", []string{"src", "/dev/sda"}, RiskCritical, ReasonDeviceWrite},
		{"cp", []string{"src", "/dev/null"}, RiskMedium, ReasonFileMutation},
		{"cp", []string{"src", "/etc/passwd"}, RiskCritical, ReasonDestructive},
		{"mv", []string{"src", "/etc/sudoers.d/x"}, RiskCritical, ReasonDestructive},
		{"mv", []string{"src", "/etc/pam.d/x"}, RiskCritical, ReasonDestructive},
		{"ln", []string{"-s", "a", "b"}, RiskMedium, ReasonFileMutation},

		{"chmod", []string{"644", "/tmp/x"}, RiskMedium, ReasonFileMutation},
		{"chmod", []string{"644"}, RiskMedium, ReasonFileMutation},
		{"chmod", []string{"-R", "755", "/etc"}, RiskCritical, ReasonDestructive},
		{"chmod", []string{"755", "/etc"}, RiskHigh, ReasonSystemConfig},
		{"chmod", []string{"--recursive", "755", "/tmp/x"}, RiskMedium, ReasonFileMutation},
		{"chmod", []string{"-R", "755", "/var/tmp/x"}, RiskMedium, ReasonFileMutation},

		{"chown", []string{"root", "/tmp/x"}, RiskMedium, ReasonFileMutation},
		{"chown", []string{"root"}, RiskMedium, ReasonFileMutation},
		{"chown", []string{"-R", "root", "/etc"}, RiskCritical, ReasonDestructive},
		{"chown", []string{"root", "/etc"}, RiskHigh, ReasonSystemConfig},
		{"chown", []string{"--recursive", "root", "/tmp/x"}, RiskMedium, ReasonFileMutation},
		{"chgrp", []string{"root", "/etc"}, RiskHigh, ReasonSystemConfig},
		{"chgrp", []string{"-R", "root", "/etc"}, RiskCritical, ReasonDestructive},

		{"dd", []string{"if=/tmp/x", "of=/tmp/y"}, RiskMedium, ReasonFileMutation},
		{"dd", []string{"of=/dev/sda"}, RiskCritical, ReasonDeviceWrite},
		{"dd", []string{"of=/dev/null"}, RiskMedium, ReasonFileMutation},

		{"sed", []string{"-i", "s/a/b/", "/etc/passwd"}, RiskCritical, ReasonDestructive},
		{"sed", []string{"-i", "s/a/b/", "/tmp/x"}, RiskMedium, ReasonFileMutation},
		{"sed", []string{"s/a/b/", "/tmp/x"}, RiskLow, ""},
		{"sed", []string{"-n", "p"}, RiskLow, ""},
		{"sed", []string{"-i", "-e", "s/a/b/", "/etc/x"}, RiskCritical, ReasonDestructive},
		{"sed", []string{"--in-place", "--expression=s/a/b/", "/etc/x"}, RiskCritical, ReasonDestructive},
		{"sed", []string{"--in-place", "--expression", "s/a/b/", "/etc/x"}, RiskCritical, ReasonDestructive},
		{"sed", []string{"--in-place", "--file=s", "/etc/x"}, RiskCritical, ReasonDestructive},
		{"sed", []string{"-es/a/b/", "-i", "/etc/x"}, RiskCritical, ReasonDestructive},
		{"sed", []string{"-i", "-f", "s", "/etc/x"}, RiskCritical, ReasonDestructive},
		{"sed", []string{"-e", "p", "-l", "2", "-i", "/etc/x"}, RiskCritical, ReasonDestructive},
		{"sed", []string{"-e"}, RiskLow, ""},
		{"sed", []string{"-i", "s/a/b/", "/tmp/x", "--", "/etc/x"}, RiskCritical, ReasonDestructive},

		{"tar", []string{"-xf", "a.tar"}, RiskMedium, ReasonFileMutation},
		{"tar", []string{"-tf", "a.tar"}, RiskLow, ""},
		{"tar", []string{"-t"}, RiskLow, ""},
		{"tar", []string{"-xf", "a.tar", "-C", "/opt"}, RiskHigh, ReasonExtract},
		{"tar", []string{"-x", "-C", "/opt"}, RiskHigh, ReasonExtract},
		{"tar", []string{"-x", "-Ctmp"}, RiskMedium, ReasonFileMutation},
		{"tar", []string{"-czf", "a.tgz", "/tmp/x"}, RiskMedium, ReasonFileMutation},
		{"tar", []string{"--extract", "--directory=/opt"}, RiskHigh, ReasonExtract},
		{"tar", []string{"--extract", "--directory=rel"}, RiskMedium, ReasonFileMutation},
		{"tar", []string{"--extract", "-P"}, RiskHigh, ReasonExtract},
		{"tar", []string{"--absolute-names", "--extract"}, RiskHigh, ReasonExtract},
		{"tar", []string{"--list", "-f", "a.tar"}, RiskLow, ""},
		{"tar", []string{"--get", "--directory=/opt"}, RiskHigh, ReasonExtract},
		{"tar", []string{"-f"}, RiskMedium, ReasonFileMutation},
		{"tar", []string{"-f", "a.tar"}, RiskMedium, ReasonFileMutation},
		{"tar", []string{"-P", "-x"}, RiskHigh, ReasonExtract},
		{"tar", []string{"-c", "-f", "a.tar"}, RiskMedium, ReasonFileMutation},

		{"find", []string{".", "-delete"}, RiskHigh, ReasonDestructive},
		{"find", []string{".", "-exec", "rm", "{}", ";"}, RiskHigh, ReasonDestructive},
		{"find", []string{".", "-exec", "cat", "{}", ";"}, RiskHigh, ReasonInterpreter},
		{"find", []string{".", "-exec"}, RiskHigh, ReasonInterpreter},
		{"find", []string{".", "-execdir", "mkfs.ext4", "x"}, RiskHigh, ReasonDestructive},
		{"find", []string{".", "-ok", "rm", "x"}, RiskHigh, ReasonDestructive},
		{"find", []string{".", "-okdir", "cat", "x"}, RiskHigh, ReasonInterpreter},
		{"find", []string{".", "-fprint", "out"}, RiskHigh, ReasonDestructive},
		{"find", []string{".", "-fprint0", "out"}, RiskHigh, ReasonDestructive},
		{"find", []string{".", "-fprintf", "f", "%p"}, RiskHigh, ReasonDestructive},
		{"find", []string{".", "-fls", "out"}, RiskHigh, ReasonDestructive},
		{"find", []string{".", "-name", "*.txt"}, RiskLow, ""},
		{"find", nil, RiskLow, ""},

		{"git", []string{"status"}, RiskLow, ""},
		{"git", []string{"push"}, RiskHigh, ReasonVCSWrite},
		{"git", []string{"clone", "u"}, RiskHigh, ReasonNetwork},
		{"git", []string{"fetch"}, RiskHigh, ReasonNetwork},
		{"git", []string{"pull"}, RiskHigh, ReasonNetwork},
		{"git", []string{"submodule", "x"}, RiskHigh, ReasonNetwork},
		{"git", []string{"ls-remote"}, RiskHigh, ReasonNetwork},
		{"git", []string{"archive", "x"}, RiskHigh, ReasonNetwork},
		{"git", []string{"branch", "-d", "x"}, RiskHigh, ReasonVCSWrite},
		{"git", []string{"branch", "-D", "x"}, RiskHigh, ReasonVCSWrite},
		{"git", []string{"tag", "-m", "msg"}, RiskHigh, ReasonVCSWrite},
		{"git", []string{"remote", "--delete", "o"}, RiskHigh, ReasonVCSWrite},
		{"git", []string{"branch", "--move", "a", "b"}, RiskHigh, ReasonVCSWrite},
		{"git", []string{"branch", "--rename", "a"}, RiskHigh, ReasonVCSWrite},
		{"git", []string{"branch", "-f", "x"}, RiskHigh, ReasonVCSWrite},
		{"git", []string{"branch", "--force", "x"}, RiskHigh, ReasonVCSWrite},
		{"git", []string{"branch"}, RiskLow, ""},
		{"git", []string{"tag", "v1"}, RiskLow, ""},
		{"git", []string{"remote", "add", "o", "u"}, RiskLow, ""},
		{"git", []string{"commit", "-m", "x"}, RiskMedium, ReasonFileMutation},
		{"git", []string{"-C", "dir", "status"}, RiskLow, ""},
		{"git", []string{"--git-dir=/r", "status"}, RiskLow, ""},
		{"git", []string{"--git-dir", "/r", "status"}, RiskLow, ""},
		{"git", []string{"-c", "k=v", "status"}, RiskLow, ""},
		{"git", []string{"--work-tree", "/w", "log"}, RiskLow, ""},
		{"git", []string{"--git-dir=/r", "push"}, RiskHigh, ReasonVCSWrite},

		{"systemctl", nil, RiskHigh, ReasonServiceControl},
		{"systemctl", []string{"reboot"}, RiskCritical, ReasonPowerControl},
		{"systemctl", []string{"status", "nginx"}, RiskLow, ""},
		{"systemctl", []string{"restart", "nginx"}, RiskHigh, ReasonServiceControl},
		{"systemctl", []string{"--", "status"}, RiskLow, ""},
		{"systemctl", []string{"-H", "host", "status"}, RiskLow, ""},
		{"systemctl", []string{"--type=service", "status"}, RiskLow, ""},
		{"systemctl", []string{"--type", "service", "status"}, RiskLow, ""},
		{"systemctl", []string{"--host", "h", "status"}, RiskLow, ""},
		{"systemctl", []string{"-t", "service", "status"}, RiskLow, ""},
		{"systemctl", []string{"-tfoo", "status"}, RiskLow, ""},
		{"systemctl", []string{"-q"}, RiskHigh, ReasonServiceControl},

		{"service", nil, RiskHigh, ReasonServiceControl},
		{"service", []string{"nginx", "status"}, RiskLow, ""},
		{"service", []string{"status"}, RiskLow, ""},
		{"service", []string{"--status-all"}, RiskHigh, ReasonServiceControl},
		{"service", []string{"--", "--status-all"}, RiskLow, ""},
		{"service", []string{"nginx", "restart"}, RiskHigh, ReasonServiceControl},

		{"journalctl", []string{"--vacuum-time=1d"}, RiskHigh, ReasonDestructive},
		{"journalctl", []string{"--rotate"}, RiskHigh, ReasonDestructive},
		{"journalctl", []string{"--flush"}, RiskHigh, ReasonDestructive},
		{"journalctl", []string{"--sync"}, RiskHigh, ReasonDestructive},
		{"journalctl", []string{"-n", "10"}, RiskLow, ""},

		{"docker", nil, RiskHigh, ReasonContainerControl},
		{"docker", []string{"ps"}, RiskLow, ""},
		{"docker", []string{"run", "alpine"}, RiskHigh, ReasonContainerExec},
		{"docker", []string{"exec", "c"}, RiskHigh, ReasonContainerExec},
		{"docker", []string{"attach", "c"}, RiskHigh, ReasonContainerExec},
		{"docker", []string{"login"}, RiskHigh, ReasonNetwork},
		{"docker", []string{"logout"}, RiskHigh, ReasonNetwork},
		{"docker", []string{"pull", "img"}, RiskHigh, ReasonNetwork},
		{"docker", []string{"push", "img"}, RiskHigh, ReasonNetwork},
		{"docker", []string{"search", "x"}, RiskHigh, ReasonNetwork},
		{"docker", []string{"image", "ls"}, RiskLow, ""},
		{"docker", []string{"image", "inspect", "x"}, RiskLow, ""},
		{"docker", []string{"image", "rm", "x"}, RiskHigh, ReasonContainerControl},
		{"docker", []string{"container", "ls"}, RiskLow, ""},
		{"docker", []string{"system", "df"}, RiskLow, ""},
		{"docker", []string{"network", "ls"}, RiskLow, ""},
		{"docker", []string{"volume", "ls"}, RiskLow, ""},
		{"docker", []string{"context", "ls"}, RiskLow, ""},
		{"docker", []string{"plugin", "ls"}, RiskLow, ""},
		{"docker", []string{"secret", "ls"}, RiskLow, ""},
		{"docker", []string{"config", "ls"}, RiskLow, ""},
		{"docker", []string{"node", "ls"}, RiskLow, ""},
		{"docker", []string{"service", "ls"}, RiskLow, ""},
		{"docker", []string{"stack", "ls"}, RiskLow, ""},
		{"docker", []string{"swarm", "ls"}, RiskLow, ""},
		{"docker", []string{"compose", "ls"}, RiskLow, ""},
		{"docker", []string{"compose", "ps"}, RiskLow, ""},
		{"docker", []string{"compose", "up"}, RiskHigh, ReasonContainerControl},
		{"docker", []string{"inspect", "x"}, RiskLow, ""},
		{"docker", []string{"bogus"}, RiskHigh, ReasonContainerControl},
		{"docker", []string{"-H", "h", "ps"}, RiskLow, ""},
		{"docker", []string{"--host", "h", "ps"}, RiskLow, ""},
		{"docker", []string{"--host=h", "ps"}, RiskLow, ""},
		{"docker", []string{"--context", "c", "image", "ls"}, RiskLow, ""},
		{"docker", []string{"-q"}, RiskHigh, ReasonContainerControl},
		{"podman", []string{"ps"}, RiskLow, ""},
		{"docker-compose", []string{"ps"}, RiskLow, ""},

		{"kubectl", nil, RiskHigh, ReasonK8sWrite},
		{"kubectl", []string{"get", "pods"}, RiskLow, ""},
		{"kubectl", []string{"config", "set", "x"}, RiskHigh, ReasonK8sWrite},
		{"kubectl", []string{"config", "view"}, RiskLow, ""},
		{"kubectl", []string{"delete", "pod", "x"}, RiskHigh, ReasonK8sWrite},
		{"kubectl", []string{"exec", "-it", "p"}, RiskHigh, ReasonK8sWrite},
		{"kubectl", []string{"--namespace", "ns", "get", "pods"}, RiskLow, ""},
		{"kubectl", []string{"-n", "ns", "get", "pods"}, RiskLow, ""},
		{"kubectl", []string{"-nns", "get", "pods"}, RiskLow, ""},
		{"kubectl", []string{"--namespace=ns", "get"}, RiskLow, ""},
		{"kubectl", []string{"--"}, RiskHigh, ReasonK8sWrite},

		{"helm", nil, RiskHigh, ReasonK8sWrite},
		{"helm", []string{"list"}, RiskLow, ""},
		{"helm", []string{"install", "x"}, RiskHigh, ReasonK8sWrite},
		{"helm", []string{"--namespace", "ns", "list"}, RiskLow, ""},
		{"helm", []string{"-n", "ns", "list"}, RiskLow, ""},
		{"helm", []string{"--namespace=ns", "list"}, RiskLow, ""},

		{"minikube", nil, RiskHigh, ReasonContainerControl},
		{"minikube", []string{"status"}, RiskLow, ""},
		{"minikube", []string{"start"}, RiskHigh, ReasonContainerControl},
		{"minikube", []string{"-p", "prof", "status"}, RiskLow, ""},
		{"minikube", []string{"-pprof", "status"}, RiskLow, ""},

		{"apt", nil, RiskMedium, ReasonPackageManager},
		{"apt", []string{"install", "pkg"}, RiskHigh, ReasonPackageManager},
		{"apt", []string{"list"}, RiskLow, ""},
		{"apt", []string{"bogus"}, RiskMedium, ReasonPackageManager},
		{"apt", []string{"-o", "x=1", "install"}, RiskHigh, ReasonPackageManager},
		{"apt", []string{"--option", "x", "install"}, RiskHigh, ReasonPackageManager},
		{"apt", []string{"--option=x", "install"}, RiskHigh, ReasonPackageManager},
		{"apt-get", []string{"install"}, RiskHigh, ReasonPackageManager},

		{"apt-mark", []string{"showmanual"}, RiskLow, ""},
		{"apt-mark", []string{"showauto"}, RiskLow, ""},
		{"apt-mark", []string{"auto", "x"}, RiskMedium, ReasonPackageManager},
		{"apt-mark", nil, RiskMedium, ReasonPackageManager},

		{"dpkg", []string{"-i", "pkg"}, RiskHigh, ReasonPackageManager},
		{"dpkg", []string{"-l"}, RiskLow, ""},
		{"dpkg", []string{"-c", "pkg"}, RiskLow, ""},
		{"dpkg", []string{"--bogus"}, RiskMedium, ReasonPackageManager},
		{"dpkg", nil, RiskMedium, ReasonPackageManager},
	}
	for i, tc := range cases {
		risk, reason := classify(tc.name, tc.argv)
		if risk != tc.risk || reason != tc.reason {
			t.Errorf("case %d: classify(%q, %q) = (%s, %q), want (%s, %q)", i, tc.name, tc.argv, risk, reason, tc.risk, tc.reason)
		}
	}
}

// TestCoverageShellparsePrefixRules checks the mkfs/wipefs/parted style
// family prefixes and unknown/empty command names.
func TestCoverageShellparsePrefixRules(t *testing.T) {
	for _, name := range []string{"mkfs.ext4", "mke2fs", "mkntfs", "mkfat", "mkvfat", "mkexfat", "mkudffs",
		"newfs", "wipefs", "blkdiscard", "blkzone", "parted", "fdisk", "cfdisk", "sfdisk", "sgdisk", "cgdisk", "gdisk"} {
		risk, reason := classify(name, nil)
		if risk != RiskCritical || reason != ReasonDestructive {
			t.Errorf("classify(%q) = (%s, %q), want critical/destructive", name, risk, reason)
		}
	}
	if risk, reason := classify("", nil); risk != RiskMedium || reason != ReasonUnknownCommand {
		t.Errorf("classify(empty) = (%s, %q)", risk, reason)
	}
	if risk, reason := classify("some-unknown-tool", nil); risk != RiskMedium || reason != ReasonUnknownCommand {
		t.Errorf("classify(unknown) = (%s, %q)", risk, reason)
	}
	// env builtins without arguments only read state and drop to low risk.
	if risk, reason := classify("export", nil); risk != RiskLow || reason != "" {
		t.Errorf("classify(export) = (%s, %q)", risk, reason)
	}
	if risk, _ := classify("export", []string{"FOO=1"}); risk != RiskMedium {
		t.Errorf("classify(export FOO=1) = %s, want medium", risk)
	}
}

// TestCoverageShellparseWrapperForms parses commands with wrapper prefixes and
// checks the unwrapped structure, exercising every wrapper option parser.
func TestCoverageShellparseWrapperForms(t *testing.T) {
	cases := []struct {
		src      string
		name     string
		argv     []string
		wrappers []string
		env      []string
		sudo     *Sudo
		su       *Su
	}{
		{src: "sudo -u root ls arg", name: "ls", argv: []string{"arg"}, sudo: &Sudo{User: "root", Args: []string{"ls", "arg"}}},
		{src: "sudo --user=root ls", sudo: &Sudo{User: "root", Args: []string{"ls"}}},
		{src: "sudo --user root ls", sudo: &Sudo{User: "root", Args: []string{"ls"}}},
		{src: "sudo -i", sudo: &Sudo{Interactive: true, Args: []string{}}},
		{src: "sudo -s -n -e ls", sudo: &Sudo{Interactive: true, NonInteractive: true, Edit: true, Args: []string{"ls"}}},
		{src: "sudoedit /etc/x", sudo: &Sudo{Edit: true, Args: []string{"/etc/x"}}},
		{src: "sudo -u", sudo: &Sudo{User: "", Args: []string{}}},
		{src: "sudo -h", sudo: &Sudo{Args: []string{}}},
		{src: "sudo -u bob -g grp ls", name: "ls", sudo: &Sudo{User: "bob", Args: []string{"ls"}}},
		{src: "sudo -g grp ls", sudo: &Sudo{Args: []string{"ls"}}},
		{src: "sudo --close-from=3 --chdir=/tmp --prompt=x --command-timeout=5 --role=r --type=t --other-user=o --host=h --chroot=/x --askpass-type=a --group=g ls",
			sudo: &Sudo{Args: []string{"ls"}}},
		{src: "sudo -C 3 -D /tmp -T 5 -r role -t type -U user -h host -R chroot -p prompt -u bob ls",
			sudo: &Sudo{User: "bob", Args: []string{"ls"}}},
		{src: "sudo -- ls", name: "ls", sudo: &Sudo{Args: []string{"ls"}}},
		{src: "sudo FOO=1 ls", name: "ls", env: []string{"FOO=1"}, sudo: &Sudo{Args: []string{"ls"}}},
		{src: "sudo -A", sudo: &Sudo{Args: []string{}}},

		{src: "su - bob -c 'id'", su: &Su{User: "bob", Login: true}},
		{src: "su -l -c id", su: &Su{Login: true}},
		{src: "su -c id", su: &Su{}},
		{src: "su bob -s /bin/bash", su: &Su{User: "bob"}},
		{src: "su bob -s/bin/bash", su: &Su{User: "bob"}},
		{src: "su bob extra", su: &Su{User: "bob"}},
		{src: "su --login bob", su: &Su{User: "bob", Login: true}},
		{src: "su --command 'id'", su: &Su{}},
		{src: "su --command=id", su: &Su{}},
		{src: "su --session-command 'id'", su: &Su{}},
		{src: "su --shell /bin/sh bob", su: &Su{User: "bob"}},
		{src: "su --login -- bob", su: &Su{Login: true}},
		{src: "su -m -p -P", su: &Su{}},
		{src: "su -", su: &Su{Login: true}},
		{src: "su --shell=/bin/bash bob", su: &Su{User: "bob"}},

		{src: "env -u FOO ls", name: "ls", wrappers: []string{"env"}},
		{src: "env -uFOO ls", wrappers: []string{"env"}},
		{src: "env -C /tmp ls", wrappers: []string{"env"}},
		{src: "env -C/tmp ls", wrappers: []string{"env"}},
		{src: "env --unset FOO ls", wrappers: []string{"env"}},
		{src: "env --unset=FOO ls", wrappers: []string{"env"}},
		{src: "env --chdir /tmp ls", wrappers: []string{"env"}},
		{src: "env --chdir=/tmp ls", wrappers: []string{"env"}},
		{src: "env -S 'echo hi' ls", wrappers: []string{"env"}},
		{src: "env --split-string 'echo hi' ls", wrappers: []string{"env"}},
		{src: "env --split-string='echo hi' ls", wrappers: []string{"env"}},
		{src: "env FOO=1 BAR=2 ls", name: "ls", wrappers: []string{"env"}, env: []string{}},
		{src: "env -- ls", name: "ls", wrappers: []string{"env"}},
		{src: "env", name: "env", wrappers: []string{"env"}, env: nil},
		{src: "env FOO=1", name: "env", wrappers: []string{"env"}, env: []string{}},
		{src: "env $FOO", name: "env", wrappers: []string{"env"}},
		{src: "env -S", wrappers: []string{"env"}},

		{src: "nice -n 5 ls", name: "ls", wrappers: []string{"nice"}},
		{src: "nice -n5 ls", name: "ls", wrappers: []string{"nice"}},
		{src: "nice --adjustment=5 ls", name: "ls", wrappers: []string{"nice"}},
		{src: "nice -5 ls", name: "ls", wrappers: []string{"nice"}},
		{src: "nice FOO=1 ls", name: "ls", wrappers: []string{"nice"}, env: []string{}},

		{src: "timeout 5 ls", name: "ls", wrappers: []string{"timeout"}},
		{src: "timeout -s KILL 5 ls", name: "ls", wrappers: []string{"timeout"}},
		{src: "timeout -sKILL 5 ls", name: "ls", wrappers: []string{"timeout"}},
		{src: "timeout -k 3 5 ls", name: "ls", wrappers: []string{"timeout"}},
		{src: "timeout --signal=KILL 5 ls", name: "ls", wrappers: []string{"timeout"}},
		{src: "timeout --signal KILL 5 ls", name: "ls", wrappers: []string{"timeout"}},
		{src: "timeout --kill-after=3 5 ls", name: "ls", wrappers: []string{"timeout"}},
		{src: "timeout --kill-after 3 5 ls", name: "ls", wrappers: []string{"timeout"}},
		{src: "timeout --foreground 5 ls", name: "ls", wrappers: []string{"timeout"}},
		{src: "timeout -- 5 ls", name: "ls", wrappers: []string{"timeout"}},
		{src: "timeout 5 FOO=1 ls", name: "ls", wrappers: []string{"timeout"}, env: []string{"FOO=1"}},
		{src: "timeout", wrappers: []string{"timeout"}},

		{src: "flock /tmp/l ls", name: "ls", wrappers: []string{"flock"}},
		{src: "flock -w 3 /tmp/l ls", name: "ls", wrappers: []string{"flock"}},
		{src: "flock -w3 /tmp/l ls", name: "ls", wrappers: []string{"flock"}},
		{src: "flock -E 2 /tmp/l ls", name: "ls", wrappers: []string{"flock"}},
		{src: "flock -c 'ls'", wrappers: []string{"flock"}},
		{src: "flock --command 'ls'", wrappers: []string{"flock"}},
		{src: "flock --command=ls", wrappers: []string{"flock"}},
		{src: "flock --timeout 3 /tmp/l ls", name: "ls", wrappers: []string{"flock"}},
		{src: "flock --timeout=3 /tmp/l ls", name: "ls", wrappers: []string{"flock"}},
		{src: "flock --conflict-exit-code 2 /tmp/l ls", name: "ls", wrappers: []string{"flock"}},
		{src: "flock --conflict-exit-code=2 /tmp/l ls", name: "ls", wrappers: []string{"flock"}},
		{src: "flock -- /tmp/l ls", name: "ls", wrappers: []string{"flock"}},
		{src: "flock -w", wrappers: []string{"flock"}},

		{src: "taskset ls", name: "ls", wrappers: []string{"taskset"}},
		{src: "taskset --cpu-list=0-3 ls", name: "ls", wrappers: []string{"taskset"}},
		{src: "taskset --cpu-list 0-3 ls", name: "ls", wrappers: []string{"taskset"}},
		{src: "taskset --cpu-list", wrappers: []string{"taskset"}},
		{src: "taskset -c 0-3 ls", name: "0-3", wrappers: []string{"taskset"}},
		{src: "taskset --pid 123 ls", name: "--pid", wrappers: []string{"taskset"}},
		{src: "taskset -- 0-3 ls", name: "0-3", wrappers: []string{"taskset"}},
		{src: "taskset -x ls", name: "ls", wrappers: []string{"taskset"}},

		{src: "ionice ls", name: "ls", wrappers: []string{"ionice"}},
		{src: "ionice -c 2 -n 7 ls", name: "ls", wrappers: []string{"ionice"}},
		{src: "ionice -c2 -n7 ls", name: "ls", wrappers: []string{"ionice"}},
		{src: "ionice -c2 ls", name: "ls", wrappers: []string{"ionice"}},
		{src: "ionice --class=2 --class-data=7 ls", name: "ls", wrappers: []string{"ionice"}},
		{src: "ionice --class 2 ls", name: "ls", wrappers: []string{"ionice"}},
		{src: "ionice --class-data 7 ls", name: "ls", wrappers: []string{"ionice"}},
		{src: "ionice --pid 123", wrappers: []string{"ionice"}},
		{src: "ionice -p 123", wrappers: []string{"ionice"}},

		{src: "bash -c 'id'", name: "bash", argv: []string{"-c", "id"}},
		{src: "bash -lc 'id'", name: "bash", argv: []string{"-lc", "id"}},
		{src: "bash -o pipefail -c 'id'", name: "bash", argv: []string{"-o", "pipefail", "-c", "id"}},
		{src: "bash --rcfile /x -c 'id'", name: "bash", argv: []string{"--rcfile", "/x", "-c", "id"}},
		{src: "bash --norc -c 'id'", name: "bash", argv: []string{"--norc", "-c", "id"}},
		{src: "bash --rcfile=/x -c 'id'", name: "bash", argv: []string{"--rcfile=/x", "-c", "id"}},
		{src: "bash -x script.sh", name: "bash", argv: []string{"script.sh"}},
		{src: "bash script.sh", name: "bash", argv: []string{"script.sh"}},
		{src: "bash -c", name: "bash", argv: []string{}},
		{src: "sh -c 'id' extra", name: "sh", argv: []string{"-c", "id", "extra"}},
		{src: "bash -- -c id", name: "bash", argv: []string{"-c", "id"}},
		{src: "bash -s", name: "bash", argv: []string{}},
		{src: "zsh -o nosuch -c 'id'", name: "zsh", argv: []string{"-o", "nosuch", "-c", "id"}},

		{src: "command -p ls", name: "ls", wrappers: []string{"command"}},
		{src: "command -v ls", name: "ls", wrappers: []string{"command"}},
		{src: "command -V ls", name: "ls", wrappers: []string{"command"}},
		{src: "command -- ls", name: "ls", wrappers: []string{"command"}},
		{src: "command -p -v", name: "command", wrappers: []string{"command"}},
		{src: "command", name: "command", wrappers: []string{"command"}},
		{src: "exec ls", name: "ls", wrappers: []string{"exec"}},
		{src: "builtin echo hi", name: "echo", argv: []string{"hi"}, wrappers: []string{"builtin"}},
		{src: "nohup ls", name: "ls", wrappers: []string{"nohup"}},
		{src: "setsid ls", name: "ls", wrappers: []string{"setsid"}},
		{src: "busybox sh -c 'id'", name: "sh", argv: []string{"-c", "id"}, wrappers: []string{"busybox"}},
		{src: "busybox sh", name: "sh", wrappers: []string{"busybox"}},
		{src: "busybox ls", name: "busybox", argv: []string{"ls"}},
		{src: "busybox", name: "busybox"},
		{src: "eval 'id'", name: "eval", argv: []string{"id"}, wrappers: []string{"eval"}},
		{src: "eval", name: "eval", wrappers: []string{"eval"}},
		{src: "trap 'id' INT", name: "trap", argv: []string{"id", "INT"}, wrappers: []string{"trap"}},
		{src: "trap - INT", name: "trap", argv: []string{"-", "INT"}, wrappers: []string{"trap"}},
		{src: "trap", name: "trap", wrappers: []string{"trap"}},
		{src: "alias ll='ls -l'", name: "alias", argv: []string{"ll=ls -l"}, wrappers: []string{"alias"}},
		{src: "alias ll=ls x='echo hi'", name: "alias", wrappers: []string{"alias"}},
		{src: "alias ll", name: "alias", argv: []string{"ll"}, wrappers: []string{"alias"}},
		{src: "alias", name: "alias", wrappers: []string{"alias"}},

		// Wrapper chains exercise repeated unwrapping and assignment handling.
		{src: "sudo -u root env FOO=1 timeout 5 ls", name: "ls", argv: nil, wrappers: []string{"env", "timeout"}, env: []string{},
			sudo: &Sudo{User: "root", Args: []string{"env", "FOO=1", "timeout", "5", "ls"}}},
		{src: "env FOO=1 nohup nice -n 5 ls", name: "ls", wrappers: []string{"env", "nohup", "nice"}, env: []string{}},
	}
	for _, tc := range cases {
		a := Parse(tc.src)
		if a.Unparsed {
			t.Errorf("%q: unexpectedly unparsed: %v", tc.src, a.Reasons)
			continue
		}
		if len(a.Commands) == 0 {
			t.Errorf("%q: no commands parsed", tc.src)
			continue
		}
		cmd := a.Commands[0]
		if tc.name != "" && cmd.Name != tc.name {
			t.Errorf("%q: Name = %q, want %q", tc.src, cmd.Name, tc.name)
		}
		if tc.argv != nil {
			if strings.Join(cmd.Argv, "\x00") != strings.Join(tc.argv, "\x00") {
				t.Errorf("%q: Argv = %q, want %q", tc.src, cmd.Argv, tc.argv)
			}
		}
		if tc.wrappers != nil && strings.Join(cmd.Wrappers, "\x00") != strings.Join(tc.wrappers, "\x00") {
			t.Errorf("%q: Wrappers = %q, want %q", tc.src, cmd.Wrappers, tc.wrappers)
		}
		if tc.env != nil && strings.Join(cmd.Env, "\x00") != strings.Join(tc.env, "\x00") {
			t.Errorf("%q: Env = %q, want %q", tc.src, cmd.Env, tc.env)
		}
		if tc.sudo != nil {
			if cmd.Sudo == nil {
				t.Errorf("%q: Sudo = nil, want %+v", tc.src, tc.sudo)
			} else if cmd.Sudo.User != tc.sudo.User || cmd.Sudo.Interactive != tc.sudo.Interactive ||
				cmd.Sudo.NonInteractive != tc.sudo.NonInteractive || cmd.Sudo.Edit != tc.sudo.Edit ||
				strings.Join(cmd.Sudo.Args, "\x00") != strings.Join(tc.sudo.Args, "\x00") {
				t.Errorf("%q: Sudo = %+v, want %+v", tc.src, *cmd.Sudo, *tc.sudo)
			}
		}
		if tc.su != nil {
			if cmd.Su == nil {
				t.Errorf("%q: Su = nil, want %+v", tc.src, tc.su)
			} else if cmd.Su.User != tc.su.User || cmd.Su.Login != tc.su.Login {
				t.Errorf("%q: Su = %+v, want %+v", tc.src, *cmd.Su, *tc.su)
			}
		}
	}
}

// TestCoverageShellparseHelpers unit-tests the pure helper functions used by
// the parser tables and word scanners.
func TestCoverageShellparseHelpers(t *testing.T) {
	// unescapeDouble drops the backslash only before its special set.
	for _, tc := range []struct{ in, want string }{
		{`\$`, "$"},
		{`\"`, `"`},
		{"\\`", "`"},
		{`\\`, `\`},
		{"\\\n", ""},
		{`\n`, `\n`},
		{`\`, `\`},
		{`plain`, `plain`},
	} {
		if got := unescapeDouble(tc.in); got != tc.want {
			t.Errorf("unescapeDouble(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// hasGlobOrBrace detects unescaped globs and brace expansion only.
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"*", true}, {"a?b", true}, {"a*b", true}, {"[abc]", true}, {"[abc", false},
		{`\*`, false}, {`\[a]`, false}, {`\\`, false}, {"{a,b}", true}, {"{a}", false},
		{"{a..b}", true}, {"{1..3}", true}, {"a{b,c}d", true}, {"{a,b", false},
		{"{a b,c}", false}, {"{a,b", false}, {"{a}{b,c}", true}, {"}", false},
		{`{a\,b}`, true}, {"a]b", false}, {"", false}, {"plain", false},
	} {
		if got := hasGlobOrBrace(tc.in); got != tc.want {
			t.Errorf("hasGlobOrBrace(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}

	// normalizePath collapses slashes and dot segments and folds $HOME to ~.
	for _, tc := range []struct{ in, want string }{
		{"$HOME", "~"}, {"${HOME}", "~"}, {"$HOME/a/b", "~/a/b"}, {"${HOME}/a/b", "~/a/b"},
		{"~", "~"}, {"~/", "~/"}, {"~/a/./b", "~/a/b"}, {"~/a/../b", "~/b"},
		{"/a/./b/../c", "/a/c"}, {"//a//b/", "/a/b"}, {"/../a", "/a"}, {"a/../b", "b"},
		{"../a", "../a"}, {"a/../../b", "../b"}, {"a/../../b", "../b"}, {".", ""}, {"", ""},
		{"/", "/"}, {"a..b", "a..b"}, {"x/y/..", "x"}, {"a/b/c", "a/b/c"}, {"..", ".."},
	} {
		if got := normalizePath(tc.in); got != tc.want {
			t.Errorf("normalizePath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, tc := range []struct{ in, want string }{
		{"", "~"}, {"~", "~"}, {"~/a/./b", "~/a/b"}, {"/a/../b", "~/b"}, {"/", "~/"},
	} {
		if got := cleanPath(tc.in); got != tc.want {
			t.Errorf("cleanPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// isUnder and the target predicates.
	if !isUnder("/etc/hosts", "/etc", "/boot") || isUnder("/etcetera", "/etc") || !isUnder("/boot", "/boot") {
		t.Error("isUnder disagreement")
	}
	if !isSensitiveEtc("/etc/shadow") || !isSensitiveEtc("/etc/sudoers.d/x") || !isSensitiveEtc("/etc/pam.d/login") || isSensitiveEtc("/etc/hosts") {
		t.Error("isSensitiveEtc disagreement")
	}
	if isDeviceTarget("/dev/null") || isDeviceTarget("/dev/tcp/1.2.3.4/80") || isDeviceTarget("/tmp/x") || !isDeviceTarget("/dev/sda") {
		t.Error("isDeviceTarget disagreement")
	}
	if isRootLevelTarget("") || !isRootLevelTarget("~") || !isRootLevelTarget("~/x") || !isRootLevelTarget("*") ||
		!isRootLevelTarget("/*") || !isRootLevelTarget("/usr/bin") || !isRootLevelTarget("/var") ||
		!isRootLevelTarget("/var/*") || isRootLevelTarget("/var/tmp") || isRootLevelTarget("relative") {
		t.Error("isRootLevelTarget disagreement")
	}
	if !strings.HasPrefix(normalizePath("x"), "x") {
		t.Error("normalizePath lost a plain name")
	}

	// operands skips options but keeps everything after --.
	ops := operands([]string{"-a", "--", "-b", "c"})
	if strings.Join(ops, ",") != "-b,c" {
		t.Errorf("operands = %q", ops)
	}
	if got := operands([]string{"-", "x"}); strings.Join(got, ",") != "-,x" {
		t.Errorf("operands(-) = %q", got)
	}
	if got := operands(nil); got == nil || len(got) != 0 {
		t.Errorf("operands(nil) = %q", got)
	}

	// hasShort / hasLong.
	if !hasShort([]string{"-R"}, 'R') || !hasShort([]string{"-aR"}, 'R') || !hasShort([]string{"-a", "-R"}, 'R') ||
		hasShort([]string{"--recursive"}, 'R') || hasShort([]string{"-"}, 'R') || hasShort([]string{"xR"}, 'R') {
		t.Error("hasShort disagreement")
	}
	if !hasLong([]string{"--recursive"}, "recursive") || !hasLong([]string{"--recursive=yes"}, "recursive") ||
		hasLong([]string{"--recursiv"}, "recursive") || hasLong([]string{"-recursive"}, "recursive") {
		t.Error("hasLong disagreement")
	}

	// splitLong.
	for _, tc := range []struct {
		in   string
		name string
		val  string
		has  bool
	}{
		{"--user=root", "user", "root", true}, {"--user", "user", "", false},
		{"--a=b=c", "a", "b=c", true}, {"user", "user", "", false}, {"--", "", "", false},
	} {
		n, v, h := splitLong(tc.in)
		if n != tc.name || v != tc.val || h != tc.has {
			t.Errorf("splitLong(%q) = (%q,%q,%v)", tc.in, n, v, h)
		}
	}

	// verb option handling.
	for _, tc := range []struct {
		argv  []string
		value map[string]bool
		short string
		want  string
	}{
		{[]string{"--", "x"}, nil, "", "x"},
		{[]string{"--"}, nil, "", ""},
		{[]string{"-"}, nil, "", "-"},
		{nil, nil, "", ""},
		{[]string{"--opt", "val", "cmd"}, map[string]bool{"opt": true}, "", "cmd"},
		{[]string{"--opt=val", "cmd"}, map[string]bool{"opt": true}, "", "cmd"},
		{[]string{"--unknown", "cmd"}, nil, "", "cmd"},
		{[]string{"-o", "val", "cmd"}, nil, "o", "cmd"},
		{[]string{"-oval", "cmd"}, nil, "o", "cmd"},
		{[]string{"-x", "cmd"}, nil, "o", "cmd"},
		{[]string{"-xy", "cmd"}, nil, "o", "cmd"},
		{[]string{"-"}, nil, "o", "-"},
		{[]string{"plain"}, nil, "", "plain"},
		{[]string{"--opt"}, map[string]bool{"opt": true}, "", ""},
	} {
		if got := verb(tc.argv, tc.value, tc.short); got != tc.want {
			t.Errorf("verb(%q,%v,%q) = %q, want %q", tc.argv, tc.value, tc.short, got, tc.want)
		}
	}

	// longValue / shortValue consume a separate word only when literal.
	ws := []wordInfo{{text: "cmd"}, {text: "--user"}, {text: "bob"}, {text: "$X", expansion: true}}
	if got := longValue(ws, 1, true); got != 1 {
		t.Errorf("longValue(hasVal) = %d", got)
	}
	if got := longValue(ws, 1, false); got != 2 {
		t.Errorf("longValue(separate) = %d", got)
	}
	if got := longValue(ws, 3, false); got != 3 {
		t.Errorf("longValue(expansion) = %d", got)
	}
	if got := longValue(ws, 2, false); got != 2 {
		t.Errorf("longValue(next is expansion) = %d", got)
	}
	if j, val := shortValue(ws, 1, 0, "user"); j != 1 || val != "ser" {
		t.Errorf("shortValue(rest) = %d %q", j, val)
	}
	if j, val := shortValue(ws, 1, 0, "u"); j != 2 || val != "bob" {
		t.Errorf("shortValue(next) = %d %q", j, val)
	}
	if j, val := shortValue(ws, 3, 0, "u"); j != 3 || val != "" {
		t.Errorf("shortValue(expansion) = %d %q", j, val)
	}
	if j, val := shortValue(ws, 2, 0, "u"); j != 2 || val != "" {
		t.Errorf("shortValue(none) = %d %q", j, val)
	}

	// Array and naked assignments render through assignText.
	a := Parse("x=(a b)")
	if a.Unparsed || len(a.Commands) == 0 || !strings.Contains(strings.Join(a.Commands[0].Env, ","), "x=(a b)") {
		t.Errorf("array assignment parse = %+v", a.Commands)
	}
	a = Parse("x=($Y \"z\")")
	if a.Unparsed || len(a.Commands) == 0 {
		t.Errorf("expanding array assignment parse = %+v", a.Commands)
	}
}

// TestCoverageShellparseRiskHelpers checks the Risk rank fallback, HasReason
// and Level behaviour directly.
func TestCoverageShellparseRiskHelpers(t *testing.T) {
	if got := Risk("bogus").rank(); got != 4 {
		t.Fatalf("unknown risk rank = %d, want 4", got)
	}
	a := &Analysis{Reasons: []string{ReasonPipe}, Risk: RiskLow}
	if !a.HasReason(ReasonPipe) || a.HasReason(ReasonList) {
		t.Fatal("HasReason disagreement")
	}
	if a.Level() != LevelL1 {
		t.Fatalf("empty low analysis level = %s, want L1", a.Level())
	}
	a = &Analysis{Commands: []Command{{Level: LevelL2}}, Risk: RiskLow}
	if a.Level() != LevelL2 {
		t.Fatalf("L2 analysis level = %s", a.Level())
	}
	if got := raiseLevel(LevelL2, RiskHigh); got != LevelL3 {
		t.Fatalf("raiseLevel(L2, high) = %s", got)
	}
	if got := raiseLevel(LevelL1, RiskMedium); got != LevelL2 {
		t.Fatalf("raiseLevel(L1, medium) = %s", got)
	}
}
