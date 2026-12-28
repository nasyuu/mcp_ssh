package shellparse

import (
	"math/rand"
	"strings"
	"sync"
	"testing"
)

// want describes the expected outcome of Parse. Unset fields are not checked.
type want struct {
	risk       Risk
	level      string
	reasons    []string // every listed reason must be present
	noReasons  []string // none of these reasons may be present
	cmds       int      // number of simple commands (-1 = don't check)
	name       string   // name of the first command
	argv       []string // argv of the first command (checked when non-nil)
	raw        string   // Raw of the first command (checked when non-empty)
	expansion  bool     // first command uses expansions
	sudo       *Sudo    // first command runs under sudo
	su         *Su      // first command runs under su
	pipes      int
	lists      int
	subshells  int
	heredocs   int
	redirects  int
	op         string // Op of the first redirect (checked with redirects)
	target     string // Target of the first redirect
	fd         int
	checkFd    bool
	functions  int
	background bool
	control    bool
	unparsed   bool
	summary    string // Summary must contain
	notIn      string // Summary must not contain
}

func w(risk Risk, level string) want {
	return want{risk: risk, level: level, cmds: -1, pipes: -1, lists: -1, subshells: -1, heredocs: -1, functions: -1}
}

func (x want) n(cmds int) want          { x.cmds = cmds; return x }
func (x want) r(reasons ...string) want { x.reasons = reasons; return x }
func (x want) nr(no ...string) want     { x.noReasons = no; return x }
func (x want) cmd(name string, argv ...string) want {
	x.name = name
	x.argv = argv
	return x
}
func (x want) rawIs(raw string) want { x.raw = raw; return x }
func (x want) exp() want             { x.expansion = true; return x }
func (x want) sudoU(user string, args ...string) want {
	x.sudo = &Sudo{User: user, Args: args}
	return x
}
func (x want) suU(user string, login bool) want {
	x.su = &Su{User: user, Login: login}
	return x
}
func (x want) npipes(n int) want  { x.pipes = n; return x }
func (x want) nlists(n int) want  { x.lists = n; return x }
func (x want) subs(n int) want    { x.subshells = n; return x }
func (x want) heredoc(n int) want { x.heredocs = n; return x }
func (x want) funcs(n int) want   { x.functions = n; return x }
func (x want) redir(n int, op, target string, fd int) want {
	x.redirects = n
	x.op = op
	x.target = target
	x.fd = fd
	x.checkFd = true
	return x
}
func (x want) bg() want          { x.background = true; return x }
func (x want) ctl() want         { x.control = true; return x }
func (x want) unp() want         { x.unparsed = true; return x }
func (x want) sum(s string) want { x.summary = s; return x }
func (x want) not(s string) want { x.notIn = s; return x }

var parseCases = []struct {
	src  string
	want want
}{
	// --- read-only commands -------------------------------------------------
	{"ls -l", w(RiskLow, "L1").n(1).cmd("ls", "-l")},
	{"cat /etc/hosts", w(RiskLow, "L1").n(1).cmd("cat", "/etc/hosts")},
	{"grep -n foo bar.txt", w(RiskLow, "L1").n(1).cmd("grep", "-n", "foo", "bar.txt")},
	{"echo \"hello world\"", w(RiskLow, "L1").n(1).cmd("echo", "hello world")},
	{"echo 'single quoted' \"double quoted\"", w(RiskLow, "L1").n(1).cmd("echo", "single quoted", "double quoted")},
	{"echo 'héllo wörld' 日本語", w(RiskLow, "L1").n(1).cmd("echo", "héllo wörld", "日本語")},
	{"printf '%s\\n' a b", w(RiskLow, "L1").n(1).cmd("printf", "%s\\n", "a", "b")},
	{"ps aux", w(RiskLow, "L1").n(1).cmd("ps", "aux")},
	{"which ls", w(RiskLow, "L1").n(1).cmd("which", "ls")},
	{"sleep 30", w(RiskLow, "L1").n(1).cmd("sleep", "30")},
	{"cd /tmp", w(RiskLow, "L1").n(1).cmd("cd", "/tmp")},
	{"find . -name '*.go'", w(RiskLow, "L1").n(1).cmd("find", ".", "-name", "*.go")},
	{"sed 's/a/b/' file", w(RiskLow, "L1").n(1).cmd("sed", "s/a/b/", "file")},
	{"awk '{print $1}' f", w(RiskLow, "L1").n(1).cmd("awk", "{print $1}", "f")},
	{"git status", w(RiskLow, "L1").n(1).cmd("git", "status")},
	{"git log --oneline -5", w(RiskLow, "L1").n(1).cmd("git", "log", "--oneline", "-5")},
	{"docker ps -a", w(RiskLow, "L1").n(1).cmd("docker", "ps", "-a")},
	{"kubectl get pods -A", w(RiskLow, "L1").n(1).cmd("kubectl", "get", "pods", "-A")},
	{"systemctl status nginx", w(RiskLow, "L1").n(1).cmd("systemctl", "status", "nginx")},
	{"journalctl -u nginx -n 50", w(RiskLow, "L1").n(1).cmd("journalctl", "-u", "nginx", "-n", "50")},
	{"ip addr show", w(RiskLow, "L1").n(1).cmd("ip", "addr", "show")},
	{"ss -tlnp", w(RiskLow, "L1").n(1).cmd("ss", "-tlnp")},
	{"mount", w(RiskLow, "L1").n(1).cmd("mount")},
	{"kill -l", w(RiskLow, "L1").n(1).cmd("kill", "-l")},
	{"crontab -l", w(RiskLow, "L1").n(1).cmd("crontab", "-l")},
	{"tar -tzf a.tgz", w(RiskLow, "L1").n(1).cmd("tar", "-tzf", "a.tgz")},
	{"dpkg -l curl", w(RiskLow, "L1").n(1).cmd("dpkg", "-l", "curl").nr("package-manager")},
	{"umask", w(RiskLow, "L1").n(1).cmd("umask")},
	{"date -u +%Y", w(RiskLow, "L1").n(1).cmd("date", "-u", "+%Y")},
	{":", w(RiskLow, "L1").n(1).cmd(":")},
	{"echo 'a  b'", w(RiskLow, "L1").n(1).cmd("echo", "a  b").rawIs("echo 'a  b'")},
	{"true && false", w(RiskLow, "L2").n(2)},
	{"[ -f x ]", w(RiskLow, "L1").n(1).cmd("[", "-f", "x", "]")},

	// --- empty / comments ---------------------------------------------------
	{"", w(RiskLow, "L1").n(0).sum("empty command")},
	{"   \t\n ", w(RiskLow, "L1").n(0).sum("empty command")},
	{"# only a comment", w(RiskLow, "L1").n(0).sum("empty command")},
	{"# leading\nls # trailing\n", w(RiskLow, "L1").n(1).cmd("ls")},

	// --- pipes / lists ------------------------------------------------------
	{"ls -l | grep foo | wc -l", w(RiskLow, "L2").n(3).cmd("ls", "-l").npipes(1)},
	{"cat /etc/passwd | grep root", w(RiskLow, "L2").n(2).npipes(1)},
	{"ps aux | grep nginx", w(RiskLow, "L2").n(2).npipes(1)},
	{"pwd; whoami", w(RiskLow, "L2").n(2).nlists(1)},
	{"cd /tmp && ls", w(RiskLow, "L2").n(2).nlists(1)},
	{"ls || echo fail", w(RiskLow, "L2").n(2).nlists(1)},
	{"{ ls; pwd; }", w(RiskLow, "L2").n(2)},
	{"! ls", w(RiskLow, "L2").n(1)},
	{"set -e\ncd /tmp\nls -l\n", w(RiskMedium, "L2").n(3).nlists(2).r("env-assignment")},
	{"cat x | tee y", w(RiskHigh, "L3").n(2).npipes(1).r("pipe", "file-mutation")},
	{"ls | xargs rm", w(RiskHigh, "L3").n(2).npipes(1).r("pipe", "interpreter")},
	{"ls && rm -f x", w(RiskHigh, "L3").n(2).r("list", "file-mutation")},
	{"printf x | ssh host 'cat > f'", w(RiskHigh, "L3").n(2).npipes(1).r("network", "pipe")},

	// --- redirections -------------------------------------------------------
	{"cat < /etc/hosts", w(RiskLow, "L1").n(1).redir(1, "in", "/etc/hosts", 0)},
	{"ls 2> /dev/null", w(RiskLow, "L2").n(1).redir(1, "out", "/dev/null", 2)},
	{"ls > /dev/null 2>&1", w(RiskLow, "L2").n(1).redir(2, "out", "/dev/null", 1)},
	{"ls 2>&1 1>&2", w(RiskLow, "L2").n(1).redir(2, "fdout", "1", 2)},
	{"ls 0<&-", w(RiskLow, "L2").n(1).redir(1, "fdin", "-", 0)},
	{"ls > out.txt", w(RiskHigh, "L3").n(1).redir(1, "out", "out.txt", 1).r("write-redirect")},
	{"ls >> out.txt", w(RiskHigh, "L3").n(1).redir(1, "append", "out.txt", 1).r("write-redirect")},
	{"ls 2> err.txt", w(RiskHigh, "L3").n(1).redir(1, "out", "err.txt", 2).r("write-redirect")},
	{"ls &> all.txt", w(RiskHigh, "L3").n(1).redir(1, "out", "all.txt", 1).r("write-redirect")},
	{"ls &>> all.txt", w(RiskHigh, "L3").n(1).redir(1, "append", "all.txt", 1).r("write-redirect")},
	{"cat <> file", w(RiskHigh, "L3").n(1).redir(1, "both", "file", 1).r("write-redirect")},
	{"echo hi >&file", w(RiskHigh, "L3").n(1).redir(1, "out", "file", 1).r("write-redirect")},
	{"echo x <<< y", w(RiskLow, "L2").n(1).redir(1, "herestring", "y", 0)},
	{"exec 3> /tmp/fd3", w(RiskHigh, "L3").n(1).redir(1, "out", "/tmp/fd3", 3).r("write-redirect")},
	{"> /tmp/trunc", w(RiskHigh, "L3").n(1).redir(1, "out", "/tmp/trunc", 1).r("write-redirect")},
	{"echo x > /etc/hosts", w(RiskHigh, "L3").n(1).r("write-redirect", "system-config")},
	{"echo x > /dev/null", w(RiskLow, "L2").n(1).nr("write-redirect")},
	{"echo x > /dev/tcp/1.2.3.4/4444", w(RiskHigh, "L3").n(1).r("network")},

	// --- env assignments ----------------------------------------------------
	{"VAR=value ls", w(RiskMedium, "L2").n(1).cmd("ls").r("env-assignment")},
	{"FOO=bar", w(RiskMedium, "L2").n(1).r("env-assignment")},
	{"export FOO=bar", w(RiskMedium, "L2").n(1).cmd("export", "FOO=bar").r("env-assignment")},
	{"umask 022", w(RiskMedium, "L2").n(1).r("env-assignment")},
	{"env FOO=1 ls", w(RiskLow, "L1").n(1).cmd("ls").nr("env-assignment")},
	{"env", w(RiskLow, "L1").n(1).cmd("env")},
	{"unset FOO", w(RiskMedium, "L2").n(1).cmd("unset", "FOO").r("env-assignment")},

	// --- wrappers -----------------------------------------------------------
	{"timeout 5 ls", w(RiskLow, "L1").n(1).cmd("ls")},
	{"nice -n 5 ls", w(RiskLow, "L1").n(1).cmd("ls")},
	{"nohup ls", w(RiskLow, "L1").n(1).cmd("ls")},
	{"command -p ls", w(RiskLow, "L1").n(1).cmd("ls")},
	{"exec ls", w(RiskLow, "L1").n(1).cmd("ls")},
	{"time ls -l", w(RiskLow, "L1").n(1).cmd("ls", "-l")},
	{"env -i FOO=1 ls", w(RiskLow, "L1").n(1).cmd("ls")},

	// --- privilege escalation ------------------------------------------------
	{"sudo ls", w(RiskHigh, "L3").n(1).r("privilege-escalation").cmd("ls").sudoU("", "ls")},
	{"sudo -u alice ls -l", w(RiskHigh, "L3").n(1).r("privilege-escalation").cmd("ls", "-l").sudoU("alice", "ls", "-l")},
	{"sudo -n -u root rm -rf /", w(RiskCritical, "L3").n(1).r("privilege-escalation", "destructive-command").cmd("rm", "-rf", "/").sudoU("root", "rm", "-rf", "/")},
	{"sudo -i", w(RiskHigh, "L3").n(1).r("privilege-escalation").sudoU("")},
	{"sudo --user=root -i", w(RiskHigh, "L3").n(1).r("privilege-escalation").sudoU("root")},
	{"sudo -in ls", w(RiskHigh, "L3").n(1).r("privilege-escalation").cmd("ls").sudoU("", "ls")},
	{"sudoedit /etc/fstab", w(RiskHigh, "L3").n(1).r("privilege-escalation", "file-mutation")},
	{"su - root", w(RiskHigh, "L3").n(1).r("privilege-escalation").suU("root", true)},
	{"su -c 'ls -l' root", w(RiskHigh, "L3").n(2).r("privilege-escalation").suU("root", false)},
	{"su root", w(RiskHigh, "L3").n(1).r("privilege-escalation").suU("root", false)},
	{"sudo su -", w(RiskHigh, "L3").n(1).r("privilege-escalation").sudoU("", "su", "-").suU("", true)},
	{"sudo FOO=1 BAR=2 ls", w(RiskHigh, "L3").n(1).r("privilege-escalation", "env-assignment").cmd("ls").sudoU("", "ls")},
	{"doas ls", w(RiskHigh, "L3").n(1).r("privilege-escalation").cmd("doas", "ls")},

	// --- destructive table (critical) ---------------------------------------
	{"rm -rf /", w(RiskCritical, "L3").n(1).r("destructive-command")},
	{"rm -rf ~", w(RiskCritical, "L3").n(1).r("destructive-command")},
	{"rm -rf /tmp/build", w(RiskMedium, "L2").n(1).r("file-mutation")},
	{"rm -f file.txt", w(RiskMedium, "L2").n(1).r("file-mutation")},
	{"rm -rf ./build", w(RiskMedium, "L2").n(1).r("file-mutation")},
	{"rm -rf /home/alice", w(RiskCritical, "L3").n(1).r("destructive-command")},
	{"rm -rf /usr", w(RiskCritical, "L3").n(1).r("destructive-command").nr("file-mutation")},
	{"mkfs.ext4 /dev/sda", w(RiskCritical, "L3").n(1).r("destructive-command")},
	{"dd if=/dev/zero of=/dev/sda", w(RiskCritical, "L3").n(1).r("device-write")},
	{"dd if=in of=out", w(RiskMedium, "L2").n(1).r("file-mutation")},
	{"shutdown -h now", w(RiskCritical, "L3").n(1).r("power-control")},
	{"reboot", w(RiskCritical, "L3").n(1).r("power-control")},
	{"halt", w(RiskCritical, "L3").n(1).r("power-control")},
	{"poweroff", w(RiskCritical, "L3").n(1).r("power-control")},
	{"init 0", w(RiskCritical, "L3").n(1).r("power-control")},
	{"init 6", w(RiskCritical, "L3").n(1).r("power-control")},
	{"init 3", w(RiskHigh, "L3").n(1).r("system-change")},
	{"systemctl reboot", w(RiskCritical, "L3").n(1).r("power-control")},
	{"userdel alice", w(RiskCritical, "L3").n(1).r("account-management")},
	{"groupdel dev", w(RiskCritical, "L3").n(1).r("account-management")},
	{"passwd", w(RiskCritical, "L3").n(1).r("account-management")},
	{"passwd alice", w(RiskCritical, "L3").n(1).r("account-management")},
	{"chpasswd", w(RiskCritical, "L3").n(1).cmd("chpasswd").r("account-management")},
	{"usermod -aG docker alice", w(RiskCritical, "L3").n(1).r("account-management")},
	{"visudo", w(RiskCritical, "L3").n(1).r("account-management")},
	{"useradd bob", w(RiskHigh, "L3").n(1).r("account-management")},
	{"sed -i 's/a/b/' /etc/hosts", w(RiskCritical, "L3").n(1).r("destructive-command")},
	{"sed -i 's/a/b/' app.conf", w(RiskMedium, "L2").n(1).r("file-mutation")},
	{"ls > /dev/sda", w(RiskCritical, "L3").n(1).r("device-write").nr("write-redirect")},
	{"cp x /dev/sdb", w(RiskCritical, "L3").n(1).r("device-write")},
	{"echo x > /etc/passwd", w(RiskCritical, "L3").n(1).r("destructive-command")},
	{"echo x > /etc/sudoers", w(RiskCritical, "L3").n(1).r("destructive-command")},
	{": > /etc/shadow", w(RiskCritical, "L3").n(1).r("destructive-command")},
	{"echo x > /boot/grub/grub.cfg", w(RiskHigh, "L3").n(1).r("write-redirect", "system-config")},
	{"crontab -r", w(RiskCritical, "L3").n(1).r("destructive-command")},
	{"crontab -i -r", w(RiskCritical, "L3").n(1).r("destructive-command")},
	{"chmod -R 777 /", w(RiskCritical, "L3").n(1).r("destructive-command")},
	{"chmod -R 777 ./dist", w(RiskMedium, "L2").n(1).r("file-mutation")},
	{"chmod 755 script.sh", w(RiskMedium, "L2").n(1).r("file-mutation")},
	{"chown -R root:root /", w(RiskCritical, "L3").n(1).r("destructive-command")},
	{"chown alice: file", w(RiskMedium, "L2").n(1).r("file-mutation")},
	{"tar -xzf a.tgz -C /", w(RiskHigh, "L3").n(1).r("extract")},
	{"tar -xzf a.tgz", w(RiskMedium, "L2").n(1).nr("extract")},
	{"tar -czf a.tgz dir", w(RiskMedium, "L2").n(1).r("file-mutation")},
	{":(){ :|:& };:", w(RiskCritical, "L3").n(3).funcs(1).r("fork-bomb").bg()},
	{"f() { f; }; f", w(RiskCritical, "L3").n(2).funcs(1).r("fork-bomb")},
	{"myfunc() { ls -l; }", w(RiskLow, "L3").n(1).funcs(1)},

	// --- network / services / processes ---------------------------------------
	{"curl https://example.com", w(RiskHigh, "L3").n(1).r("network").cmd("curl", "https://example.com")},
	{"mysql --password=hunter2", w(RiskMedium, "L2").n(1).cmd("mysql", "--password=hunter2").not("hunter2")},
	{"wget http://x.test/y", w(RiskHigh, "L3").n(1).r("network")},
	{"nc -l 4444", w(RiskHigh, "L3").n(1).cmd("nc", "-l", "4444")},
	{"scp a b:c", w(RiskHigh, "L3").n(1).r("network")},
	{"rsync -a src/ dst/", w(RiskHigh, "L3").n(1).r("network")},
	{"ssh host", w(RiskHigh, "L3").n(1).r("network")},
	{"ping host", w(RiskMedium, "L2").n(1).r("network")},
	{"systemctl stop nginx", w(RiskHigh, "L3").n(1).r("service-control")},
	{"systemctl restart nginx", w(RiskHigh, "L3").n(1).r("service-control")},
	{"systemctl disable nginx", w(RiskHigh, "L3").n(1).r("service-control")},
	{"kill 1234", w(RiskHigh, "L3").n(1).cmd("kill", "1234").r("process-control")},
	{"killall python", w(RiskHigh, "L3").n(1).r("process-control")},
	{"pkill nginx", w(RiskHigh, "L3").n(1).r("process-control")},
	{"docker rm web", w(RiskHigh, "L3").n(1).r("container-control")},
	{"docker rmi img", w(RiskHigh, "L3").n(1).r("container-control")},
	{"docker exec web sh", w(RiskHigh, "L3").n(1).r("container-exec")},
	{"kubectl delete pod x", w(RiskHigh, "L3").n(1).r("k8s-write")},
	{"kubectl exec pod -- ls", w(RiskHigh, "L3").n(1).cmd("kubectl", "exec", "pod", "--", "ls").r("k8s-write")},
	{"git push origin main", w(RiskHigh, "L3").n(1).r("vcs-write")},
	{"git commit -m x", w(RiskMedium, "L2").n(1).r("file-mutation")},
	{"apt install curl", w(RiskHigh, "L3").n(1).r("package-manager")},
	{"apt-get update", w(RiskHigh, "L3").n(1).r("package-manager")},
	{"apt-cache search curl", w(RiskLow, "L1").n(1)},
	{"brew install jq", w(RiskHigh, "L3").n(1).r("package-manager")},
	{"make", w(RiskHigh, "L3").n(1).r("build")},
	{"python3 script.py", w(RiskHigh, "L3").n(1).r("interpreter")},
	{"bash script.sh", w(RiskHigh, "L3").n(1).r("interpreter")},
	{"bash -c 'rm -rf /'", w(RiskCritical, "L3").n(2).r("interpreter", "destructive-command")},
	{"sh -c \"ls\"", w(RiskHigh, "L3").n(2).r("interpreter")},
	{"eval 'ls -l'", w(RiskHigh, "L3").n(2).r("interpreter").cmd("eval")},
	{"bash -c 'ls'", w(RiskHigh, "L3").n(2).r("interpreter").cmd("bash")},
	{"source /etc/profile", w(RiskHigh, "L3").n(1).r("interpreter")},
	{"trap 'rm -rf /' EXIT", w(RiskCritical, "L3").n(2).r("destructive-command")},
	{"alias ll='ls -l'", w(RiskMedium, "L2").n(2).r("env-assignment")},
	{"ansible-playbook site.yml", w(RiskHigh, "L3").n(1).r("system-change")},
	{"journalctl --vacuum-time=1d", w(RiskHigh, "L3").n(1).r("destructive-command")},
	{"ip link set eth0 up", w(RiskHigh, "L3").n(1).r("system-change")},
	{"mount /dev/sdb1 /mnt", w(RiskHigh, "L3").n(1).r("system-change")},
	{"umount /mnt", w(RiskHigh, "L3").n(1).r("system-change")},
	{"hostnamectl set-hostname x", w(RiskHigh, "L3").n(1).r("system-change")},
	{"date -s '2020-01-01'", w(RiskHigh, "L3").n(1).r("system-change")},

	// --- substitution / subshell / heredoc / background ------------------------
	{"echo $(whoami)", w(RiskHigh, "L3").n(2).cmd("echo").r("command-substitution").exp()},
	{"echo `whoami`", w(RiskHigh, "L3").n(2).cmd("echo").r("command-substitution").exp()},
	{"cat <<EOF\nhello\nEOF", w(RiskHigh, "L3").n(1).redir(1, "heredoc", "EOF", 0).r("heredoc")},
	{"cat <<'EOF'\n$(rm -rf /)\nEOF", w(RiskHigh, "L3").n(1).heredoc(1).r("heredoc").nr("command-substitution")},
	{"cat <<EOF\n$(rm -rf /)\nEOF", w(RiskCritical, "L3").n(2).heredoc(1).r("heredoc", "command-substitution", "destructive-command")},
	{"cat <(ls)", w(RiskHigh, "L3").n(2).subs(1).r("command-substitution")},
	{"(ls; pwd)", w(RiskLow, "L3").n(2).subs(1)},
	{"(ls; pwd) | wc -l", w(RiskLow, "L3").n(3).subs(1).npipes(1)},
	{"ls &", w(RiskHigh, "L3").n(1).bg().r("background")},
	{"sleep 30 &", w(RiskHigh, "L3").n(1).bg().r("background")},
	{"for f in *.txt; do cat \"$f\"; done", w(RiskHigh, "L3").n(1).ctl().r("control-structure").exp()},
	{"if [ -f x ]; then cat x; fi", w(RiskHigh, "L3").n(2).ctl().r("control-structure")},
	{"while true; do ls; done", w(RiskHigh, "L3").n(2).ctl().r("control-structure")},
	{"case $x in a) ls;; esac", w(RiskHigh, "L3").n(1).ctl().r("control-structure").exp()},
	{"ls *.txt", w(RiskLow, "L3").n(1).exp()},
	{"ls ~", w(RiskLow, "L3").n(1).exp()},
	{"echo $HOME", w(RiskLow, "L3").n(1).exp()},
	{"echo $((1+2))", w(RiskLow, "L3").n(1).exp().nr("command-substitution")},
	{"echo {a,b}", w(RiskLow, "L3").n(1).exp()},

	// --- unparsed --------------------------------------------------------------
	{"ls |", w(RiskCritical, "L3").unp()},
	{"if then fi", w(RiskCritical, "L3").unp()},
	{"echo \"unclosed", w(RiskCritical, "L3").unp()},
	{"echo ${}", w(RiskCritical, "L3").unp()},

	// --- unknown / file mutation ------------------------------------------------
	{"frobnicate --flag", w(RiskMedium, "L2").n(1).cmd("frobnicate", "--flag").r("unknown-command")},
	{"mv a b", w(RiskMedium, "L2").n(1).cmd("mv", "a", "b").r("file-mutation")},
	{"cp -r src dst", w(RiskMedium, "L2").n(1).cmd("cp", "-r", "src", "dst").r("file-mutation")},
	{"mkdir -p a/b", w(RiskMedium, "L2").n(1).cmd("mkdir", "-p", "a/b").r("file-mutation")},
	{"touch f", w(RiskMedium, "L2").n(1).cmd("touch", "f").r("file-mutation")},
	{"ln -s a b", w(RiskMedium, "L2").n(1).cmd("ln", "-s", "a", "b").r("file-mutation")},
	{"truncate -s 0 f", w(RiskMedium, "L2").n(1).cmd("truncate", "-s", "0", "f").r("file-mutation")},
	{"tee f", w(RiskMedium, "L2").n(1).cmd("tee", "f").r("file-mutation")},
	{"find . -name '*.go' -exec rm {} \\;", w(RiskHigh, "L3").n(1).cmd("find", ".", "-name", "*.go", "-exec", "rm", "{}", ";").r("destructive-command")},
	{"find . -delete", w(RiskHigh, "L3").n(1).cmd("find", ".", "-delete").r("destructive-command")},
	{"vim /etc/fstab", w(RiskHigh, "L3").n(1).r("system-config")},
}

func checkAnalysis(t *testing.T, src string, a *Analysis, want want) {
	errf := func(format string, args ...any) { t.Errorf("%q: "+format, append([]any{src}, args...)...) }
	t.Helper()
	if a == nil {
		t.Fatal("Parse returned nil")
	}
	if a.Risk != want.risk {
		errf("Risk = %v, want %v (reasons %v)", a.Risk, want.risk, a.Reasons)
	}
	if a.Level() != want.level {
		errf("Level() = %s, want %s", a.Level(), want.level)
	}
	for _, r := range want.reasons {
		if !contains(a.Reasons, r) {
			errf("missing reason %q in %v", r, a.Reasons)
		}
	}
	for _, r := range want.noReasons {
		if contains(a.Reasons, r) {
			errf("unexpected reason %q in %v", r, a.Reasons)
		}
	}
	if a.Unparsed != want.unparsed {
		errf("Unparsed = %v, want %v", a.Unparsed, want.unparsed)
	}
	if a.Background != want.background {
		errf("Background = %v, want %v", a.Background, want.background)
	}
	if a.Control != want.control {
		errf("Control = %v, want %v", a.Control, want.control)
	}
	checks := []struct {
		name string
		got  int
		want int
	}{
		{"Pipelines", a.Pipelines, want.pipes},
		{"Lists", a.Lists, want.lists},
		{"Subshells", a.Subshells, want.subshells},
		{"Heredocs", a.Heredocs, want.heredocs},
		{"Functions", a.Functions, want.functions},
	}
	for _, c := range checks {
		if c.want >= 0 && c.got != c.want {
			errf("%s = %d, want %d", c.name, c.got, c.want)
		}
	}
	if want.cmds >= 0 && len(a.Commands) != want.cmds {
		errf("got %d commands, want %d: %+v", len(a.Commands), want.cmds, a.Commands)
	}
	if want.redirects > 0 || want.checkFd {
		if len(a.Redirects) != want.redirects {
			errf("got %d redirects, want %d: %+v", len(a.Redirects), want.redirects, a.Redirects)
		} else if want.op != "" {
			r := a.Redirects[0]
			if r.Op != want.op || r.Target != want.target || (want.checkFd && r.Fd != want.fd) {
				errf("Redirects[0] = %+v, want op=%s target=%s fd=%d", r, want.op, want.target, want.fd)
			}
		}
	}
	if (len(a.Commands) > 0) && (want.name != "" || want.argv != nil || want.raw != "" || want.expansion || want.sudo != nil || want.su != nil) {
		c := a.Commands[0]
		if want.name != "" && c.Name != want.name {
			errf("Name = %q, want %q", c.Name, want.name)
		}
		if want.argv != nil && !equalStrings(c.Argv, want.argv) {
			errf("Argv = %q, want %q", c.Argv, want.argv)
		}
		if want.raw != "" && c.Raw != want.raw {
			errf("Raw = %q, want %q", c.Raw, want.raw)
		}
		if c.Expansion != want.expansion {
			errf("Expansion = %v, want %v", c.Expansion, want.expansion)
		}
		if (c.Sudo != nil) != (want.sudo != nil) {
			errf("Sudo = %+v, want %+v", c.Sudo, want.sudo)
		} else if c.Sudo != nil {
			if c.Sudo.User != want.sudo.User || !equalStrings(c.Sudo.Args, want.sudo.Args) {
				errf("Sudo = %+v, want user %q args %q", c.Sudo, want.sudo.User, want.sudo.Args)
			}
		}
		if (c.Su != nil) != (want.su != nil) {
			errf("Su = %+v, want %+v", c.Su, want.su)
		} else if c.Su != nil {
			if c.Su.User != want.su.User || c.Su.Login != want.su.Login {
				errf("Su = %+v, want %+v", c.Su, want.su)
			}
		}
	}
	if want.summary != "" && !strings.Contains(a.Summary(), want.summary) {
		errf("Summary = %q, want it to contain %q", a.Summary(), want.summary)
	}
	if want.notIn != "" && strings.Contains(a.Summary(), want.notIn) {
		errf("Summary = %q, want it NOT to contain %q", a.Summary(), want.notIn)
	}
}

func TestParseTable(t *testing.T) {
	for _, tc := range parseCases {
		tc := tc
		t.Run(tc.src, func(t *testing.T) {
			t.Parallel()
			a := Parse(tc.src)
			checkAnalysis(t, tc.src, a, tc.want)
			for _, r := range a.Reasons {
				if !knownReasons[r] {
					t.Errorf("unknown reason identifier %q", r)
				}
			}
			if !a.Unparsed && a.Summary() == "" {
				t.Error("Summary is empty")
			}
		})
	}
}

func TestParseTableNonEmptyCommandsAreLowRiskOrMore(t *testing.T) {
	// every non-empty, parsed analysis must have at least one command unless
	// the input only contains redirects or control keywords.
	for _, tc := range parseCases {
		a := Parse(tc.src)
		if !a.Unparsed && len(a.Commands) == 0 && a.Summary() != "empty command" {
			t.Errorf("Parse(%q): no commands but Summary %q", tc.src, a.Summary())
		}
	}
}

var programCases = []struct {
	name    string
	argv    []string
	risk    Risk
	level   string
	reasons []string
	summary string
	notIn   string
}{
	{"ls", []string{"-l"}, RiskLow, "L1", nil, "ls -l", ""},
	{"cat", []string{"/etc/hosts", "$(whoami)"}, RiskLow, "L1", nil, "$(whoami)", ""},
	{"rm", []string{"-rf", "/"}, RiskCritical, "L3", []string{"destructive-command"}, "", ""},
	{"sudo", []string{"ls"}, RiskHigh, "L3", []string{"privilege-escalation"}, "", ""},
	{"curl", []string{"https://test.example"}, RiskHigh, "L3", []string{"network"}, "", ""},
	{"frobnicate", nil, RiskMedium, "L2", []string{"unknown-command"}, "", ""},
	{"mysql", []string{"-u", "root", "-p", "s3cret"}, RiskMedium, "L2", []string{"file-mutation"}, "***", "s3cret"},
	{"", nil, RiskCritical, "L3", []string{"unparsed"}, "", ""},
	{"", []string{"x"}, RiskCritical, "L3", []string{"unparsed"}, "", ""},
	{"bash", []string{"-c", "rm -rf /"}, RiskCritical, "L3", []string{"interpreter", "destructive-command"}, "", ""},
	{"cat", []string{"/etc/passwd", "|", "grep", "root"}, RiskLow, "L1", nil, "| grep root", ""},
	{"echo", []string{"a  b", "c'd", "e\"f"}, RiskLow, "L1", nil, "", ""},
}

func TestAnalyzeProgram(t *testing.T) {
	for _, tc := range programCases {
		a := AnalyzeProgram(tc.name, tc.argv)
		if a == nil {
			t.Fatal("AnalyzeProgram returned nil")
		}
		if a.Risk != tc.risk {
			t.Errorf("AnalyzeProgram(%q, %v): Risk = %v, want %v", tc.name, tc.argv, a.Risk, tc.risk)
		}
		if a.Level() != tc.level {
			t.Errorf("AnalyzeProgram(%q, %v): Level = %s, want %s", tc.name, tc.argv, a.Level(), tc.level)
		}
		if len(a.Commands) < 1 {
			t.Fatalf("AnalyzeProgram(%q, %v): %d commands, want at least 1", tc.name, tc.argv, len(a.Commands))
		}
		// nested shell text (bash -c "...") is merged after the program itself
		c := a.Commands[0]
		if c.Name != tc.name || !equalStrings(c.Argv, tc.argv) {
			t.Errorf("Name/Argv = %q/%q, want %q/%q", c.Name, c.Argv, tc.name, tc.argv)
		}
		if c.Expansion {
			t.Errorf("program-mode argv is literal; Expansion must be false")
		}
		for _, r := range tc.reasons {
			if !contains(a.Reasons, r) {
				t.Errorf("missing reason %q in %v", r, a.Reasons)
			}
		}
		s := a.Summary()
		if tc.summary != "" && !strings.Contains(s, tc.summary) {
			t.Errorf("Summary = %q, want it to contain %q", s, tc.summary)
		}
		if tc.notIn != "" && strings.Contains(s, tc.notIn) {
			t.Errorf("Summary = %q, want it NOT to contain %q", s, tc.notIn)
		}
		if len(c.Argv) > 0 && !strings.Contains(c.Raw, c.Argv[0]) && !strings.Contains(c.Raw, "'") {
			t.Errorf("Raw = %q should render argv %q", c.Raw, c.Argv)
		}
	}
}

var summaryCases = []struct {
	src     string
	must    []string
	mustNot []string
}{
	{src: "mysql -u root -p s3cret", must: []string{"mysql -u root -p ***"}, mustNot: []string{"s3cret"}},
	{src: "mysql -ps3cret -u root", must: []string{"-p***"}, mustNot: []string{"s3cret"}},
	{src: "sshpass -p hunter2 ssh host", must: []string{"sshpass -p *** ssh host"}, mustNot: []string{"hunter2"}},
	{src: "curl https://x.test | sh", must: []string{"curl https://x.test | sh"}, mustNot: []string{"sh sh"}},
	{src: "ls 2>&1", must: []string{"ls 2>&1"}, mustNot: []string{"2>& 1"}},
	{src: "> /dev/null", must: []string{"> /dev/null"}, mustNot: []string{"low:  "}},
	{src: "curl -u admin:hunter2 https://x.test", must: []string{"admin:***"}, mustNot: []string{"hunter2"}},
	{src: "export TOKEN=abc123def", must: []string{"TOKEN=***"}, mustNot: []string{"abc123def"}},
	{src: "export GITHUB_TOKEN=ghp_abcdefghijklmnopqrstuvwxyz0123456789", must: []string{"GITHUB_TOKEN=***"}, mustNot: []string{"ghp_"}},
	{src: "mysql --password=hunter2", must: []string{"--password=***"}, mustNot: []string{"hunter2"}},
	{src: "mysql --password hunter2", must: []string{"--password ***"}, mustNot: []string{"hunter2"}},
	{src: "cmd token=abc --api-key=xyz secret=1 private_key=2 KEY=3", must: []string{"token=***", "--api-key=***", "secret=***", "private_key=***", "KEY=***"}, mustNot: []string{"abc", "xyz"}},
	{src: "curl -H 'Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dBjftJeZ4CVPmB92KsuhpU2j0QkJm1r1K9Gw4j7k7l0", must: []string{"***"}, mustNot: []string{"eyJhbGci"}},
	{src: "curl -H 'X-Auth: sk-live-0123456789abcdef0123456789abcdef' https://x.test", must: []string{"***"}, mustNot: []string{"sk-live"}},
	{src: "echo keep-me-visible", must: []string{"keep-me-visible"}, mustNot: []string{"***"}},
	{src: "ls -l", must: []string{"ls -l"}, mustNot: []string{"***"}},
	{src: "echo a | grep -c b", must: []string{"echo a | grep -c b"}, mustNot: []string{"***"}},
	{src: "cat f && rm -f g", must: []string{"cat f && rm -f g"}, mustNot: []string{"***"}},
	{src: "cat f || echo x", must: []string{"cat f || echo x"}, mustNot: []string{"***"}},
	{src: "echo a; echo b", must: []string{"echo a; echo b"}, mustNot: []string{"***"}},
	{src: "export PASSWORD='p@ss word'", must: []string{"PASSWORD=***"}, mustNot: []string{"p@ss"}},
	{src: "echo < /dev/zero", must: []string{"echo < /dev/zero"}, mustNot: []string{"***"}},
	{src: "sudo -u alice ls -l", must: []string{"sudo -u alice ls -l"}, mustNot: []string{"***"}},
	{src: "cat <<EOF\nbody\nEOF", must: []string{"cat <<EOF"}, mustNot: []string{"body"}},
	{src: "", must: []string{"empty command"}, mustNot: []string{"***"}},
	{src: "if then fi", must: []string{"unparsed"}, mustNot: []string{"***"}},
}

func TestSummaryMasking(t *testing.T) {
	for _, tc := range summaryCases {
		a := Parse(tc.src)
		s := a.Summary()
		for _, m := range tc.must {
			if !strings.Contains(s, m) {
				t.Errorf("Parse(%q).Summary() = %q, want it to contain %q", tc.src, s, m)
			}
		}
		for _, m := range tc.mustNot {
			if strings.Contains(s, m) {
				t.Errorf("Parse(%q).Summary() = %q, want it NOT to contain %q", tc.src, s, m)
			}
		}
	}
}

func TestSummaryMasksProgramArgs(t *testing.T) {
	a := AnalyzeProgram("mysql", []string{"-u", "root", "-p", "s3cret"})
	if s := a.Summary(); strings.Contains(s, "s3cret") || !strings.Contains(s, "***") {
		t.Errorf("program summary leaks password: %q", s)
	}
	if !contains(a.Commands[0].Argv, "s3cret") {
		t.Errorf("Argv must keep the literal argv, got %q", a.Commands[0].Argv)
	}
}

func TestSummaryTruncates(t *testing.T) {
	a := Parse("echo " + strings.Repeat("x", 2000))
	s := a.Summary()
	if len([]rune(s)) > 400 {
		t.Errorf("Summary too long: %d runes", len([]rune(s)))
	}
	if !strings.HasSuffix(s, "…") {
		t.Error("long Summary should end with an ellipsis")
	}
}

func TestUnparsedInputFailsClosed(t *testing.T) {
	for _, src := range []string{"if then fi", "echo \"unclosed", "ls |", "echo ${}", "case x in", "for f", "x=(", "a b(("} {
		a := Parse(src)
		if !a.Unparsed {
			t.Errorf("Parse(%q): Unparsed = false, want true", src)
			continue
		}
		if a.Risk != RiskCritical || len(a.Reasons) != 1 || a.Reasons[0] != "unparsed" {
			t.Errorf("Parse(%q): Risk/Reasons = %v/%v, want critical/[unparsed]", src, a.Risk, a.Reasons)
		}
		if a.Level() != "L3" {
			t.Errorf("Parse(%q).Level() = %s, want L3", src, a.Level())
		}
		if a.Summary() == "" {
			t.Errorf("Parse(%q).Summary() is empty", src)
		}
	}
}

func TestLevelFloorByRisk(t *testing.T) {
	cases := []struct {
		src   string
		level string
	}{
		{"ls -l", "L1"},
		{"ls | wc", "L2"},
		{"ls 2>&1", "L2"},
		{"echo $x", "L3"},
		{"sudo ls", "L3"},
		{"rm -f x", "L2"},    // medium risk is never below L2
		{"frobnicate", "L2"}, // unknown command is never below L2
		{"ls > /dev/null", "L2"},
		{"cat < f", "L1"},
		{"cat f | grep x", "L2"},
		{"(ls)", "L3"},
		{"f() { ls; }", "L3"},
		{"if ls; then ls; fi", "L3"},
		{"ls &", "L3"},
		{"cat <<EOF\nx\nEOF", "L3"},
		{"VAR=x ls", "L2"},
		{"ls 2> /dev/null", "L2"},
	}
	for _, tc := range cases {
		if got := Parse(tc.src).Level(); got != tc.level {
			t.Errorf("Parse(%q).Level() = %s, want %s", tc.src, got, tc.level)
		}
	}
}

func TestParseRawOffsets(t *testing.T) {
	a := Parse("echo 'héllo wörld' | grep ü; echo end")
	if len(a.Commands) != 3 {
		t.Fatalf("got %d commands, want 3", len(a.Commands))
	}
	want := []string{"echo 'héllo wörld'", "grep ü", "echo end"}
	for i, c := range a.Commands {
		if c.Raw != want[i] {
			t.Errorf("Commands[%d].Raw = %q, want %q", i, c.Raw, want[i])
		}
	}
}

func TestSudoSuFields(t *testing.T) {
	a := Parse("sudo -n -u alice -i")
	s := a.Commands[0].Sudo
	if s == nil {
		t.Fatal("Sudo is nil")
	}
	if !s.NonInteractive || !s.Interactive || s.User != "alice" || len(s.Args) != 0 {
		t.Errorf("Sudo = %+v, want non-interactive login shell as alice", s)
	}
	a = Parse("sudo -u alice ls -l")
	s = a.Commands[0].Sudo
	if s == nil || s.User != "alice" || !equalStrings(s.Args, []string{"ls", "-l"}) {
		t.Errorf("Sudo = %+v, want user alice args [ls -l]", s)
	}
	a = Parse("su - -c 'ls' root")
	if su := a.Commands[0].Su; su == nil || su.User != "root" || !su.Login {
		t.Errorf("Su = %+v, want root login shell", su)
	}
	a = Parse("sudo -e /etc/fstab")
	if s := a.Commands[0].Sudo; s == nil || !s.Edit {
		t.Errorf("Sudo = %+v, want Edit=true", s)
	}
}

func TestRedirectOps(t *testing.T) {
	ops := map[string]string{
		"ls > f": "out", "ls >> f": "append", "ls < f": "in", "ls <> f": "both",
		"ls 2>&1": "fdout", "ls <&0": "fdin", "ls <<E\nx\nE": "heredoc", "ls <<< x": "herestring",
		"ls &> f": "out", "ls &>> f": "append", "ls >| f": "out",
	}
	for src, op := range ops {
		a := Parse(src)
		if len(a.Redirects) != 1 {
			t.Errorf("Parse(%q): %d redirects, want 1", src, len(a.Redirects))
			continue
		}
		if a.Redirects[0].Op != op {
			t.Errorf("Parse(%q).Redirects[0].Op = %q, want %q", src, a.Redirects[0].Op, op)
		}
	}
}

func TestForkBombVariants(t *testing.T) {
	for _, src := range []string{":(){ :|:& };:", "f() { f | f & }; f", "f() { f; }; f"} {
		a := Parse(src)
		if a.Risk != RiskCritical || !contains(a.Reasons, "fork-bomb") {
			t.Errorf("Parse(%q): %v %v, want critical fork-bomb", src, a.Risk, a.Reasons)
		}
	}
}

func TestParseNeverPanics(t *testing.T) {
	rng := rand.New(rand.NewSource(20261229))
	const iterations = 2000
	alphabets := []string{
		" \t\n\"'\\$`|&;<>(){}[]*?~#:=/-_.aAzZ0 9",
		"üÿ北京\r\n\"'`$${}()|&;<>&<<-<<<-",
		"\x00\x01\x7f\xff\x80\n",
	}
	for i := 0; i < iterations; i++ {
		var b strings.Builder
		n := rng.Intn(200)
		for j := 0; j < n; j++ {
			al := alphabets[rng.Intn(len(alphabets))]
			b.WriteByte(al[rng.Intn(len(al))])
		}
		src := b.String()
		a := parse(src) // no recover: a walker bug must surface as a panic here
		if a == nil {
			t.Fatalf("parse(%q) returned nil", src)
		}
		switch a.Risk {
		case RiskLow, RiskMedium, RiskHigh, RiskCritical:
		default:
			t.Fatalf("parse(%q): invalid Risk %q", src, a.Risk)
		}
		if l := a.Level(); l != "L1" && l != "L2" && l != "L3" {
			t.Fatalf("parse(%q): invalid Level %q", src, l)
		}
		if a.Unparsed && (a.Risk != RiskCritical || !contains(a.Reasons, "unparsed")) {
			t.Fatalf("parse(%q): Unparsed without critical/unparsed: %v %v", src, a.Risk, a.Reasons)
		}
		if a.Summary() == "" {
			t.Errorf("parse(%q): Summary is empty", src)
		}
	}
}

func TestParseConcurrent(_ *testing.T) {
	srcs := []string{"ls -l | grep x", "sudo -u a rm -rf /", "cat <<E\n$(id)\nE", "echo $HOME", "if then fi", "f() { f; }; f"}
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(i) + 7))
			if i%2 == 0 {
				_ = Parse(srcs[i%len(srcs)]).Summary()
				return
			}
			n := rng.Intn(64)
			src := make([]byte, n)
			for j := range src {
				src[j] = byte(rng.Intn(256))
			}
			_ = Parse(string(src)).Summary()
		}(i)
	}
	wg.Wait()
}

func TestCommandsInSourceOrder(t *testing.T) {
	a := Parse("cat a; (echo b); echo $(id); d() { ls; }")
	names := make([]string, len(a.Commands))
	for i, c := range a.Commands {
		names[i] = c.Name
	}
	want := []string{"cat", "echo", "echo", "id", "ls"}
	if !equalStrings(names, want) {
		t.Errorf("command order = %v, want %v", names, want)
	}
}

var knownReasons = map[string]bool{
	"unparsed": true, "destructive-command": true, "power-control": true, "device-write": true,
	"fork-bomb": true, "account-management": true, "privilege-escalation": true, "pipe": true, "list": true,
	"write-redirect": true, "system-config": true, "network": true, "service-control": true,
	"process-control": true, "container-control": true, "container-exec": true, "k8s-write": true,
	"vcs-write": true, "package-manager": true, "build": true, "extract": true, "interpreter": true,
	"system-change": true, "heredoc": true, "command-substitution": true, "background": true, "control-structure": true,
	"unknown-command": true, "file-mutation": true, "env-assignment": true,
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
