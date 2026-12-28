package shellparse

import "strings"

// cmdRule is one entry of the command risk tables. check, when set, inspects
// the arguments and returns ok=true when it overrides the base risk.
type cmdRule struct {
	risk   Risk
	reason string
	check  func(argv []string) (risk Risk, reason string, ok bool)
}

// prefixRules cover families such as mkfs.ext4, mkfs.vfat and mkswap.
var prefixRules = []struct {
	prefix string
	rule   cmdRule
}{
	{"mkfs", crit(ReasonDestructive)},
	{"mke2fs", crit(ReasonDestructive)},
	{"mkntfs", crit(ReasonDestructive)},
	{"mkfat", crit(ReasonDestructive)},
	{"mkvfat", crit(ReasonDestructive)},
	{"mkexfat", crit(ReasonDestructive)},
	{"mkudffs", crit(ReasonDestructive)},
	{"newfs", crit(ReasonDestructive)},
	{"wipefs", crit(ReasonDestructive)},
	{"blkdiscard", crit(ReasonDestructive)},
	{"blkzone", crit(ReasonDestructive)},
	{"parted", crit(ReasonDestructive)},
	{"fdisk", crit(ReasonDestructive)},
	{"cfdisk", crit(ReasonDestructive)},
	{"sfdisk", crit(ReasonDestructive)},
	{"sgdisk", crit(ReasonDestructive)},
	{"cgdisk", crit(ReasonDestructive)},
	{"gdisk", crit(ReasonDestructive)},
}

var rules = buildRules()

func crit(reason string) cmdRule { return cmdRule{risk: RiskCritical, reason: reason} }
func high(reason string) cmdRule { return cmdRule{risk: RiskHigh, reason: reason} }
func med(reason string) cmdRule  { return cmdRule{risk: RiskMedium, reason: reason} }
func low() cmdRule               { return cmdRule{risk: RiskLow} }

func add(r map[string]cmdRule, rule cmdRule, names ...string) {
	for _, n := range names {
		r[n] = rule
	}
}

func buildRules() map[string]cmdRule {
	r := map[string]cmdRule{}

	// Read-only commands with literal arguments.
	add(r, low(), "cat", "ls", "pwd", "echo", "printf", "grep", "egrep", "fgrep", "rg", "head", "tail", "wc",
		"ps", "df", "du", "top", "htop", "uname", "whoami", "id", "groups", "logname", "hostname", "date",
		"env", "which", "whereis", "type", "stat", "file", "find", "ss", "netstat", "journalctl",
		"systemctl", "service", "docker", "podman", "docker-compose", "podman-compose", "kubectl", "helm",
		"minikube", "git", "less", "more", "page", "basename", "dirname", "realpath", "readlink", "md5sum",
		"sha1sum", "sha256sum", "sha512sum", "cksum", "cut", "sort", "uniq", "comm", "join", "tr", "diff",
		"cmp", "nl", "column", "seq", "yes", "true", "false", "test", "[", ":", "sleep", "uptime", "free",
		"vmstat", "iostat", "mpstat", "w", "who", "last", "lastlog", "tty", "arch", "nproc", "lscpu",
		"lsblk", "lsusb", "lspci", "lsof", "pgrep", "tree", "hexdump", "xxd", "od", "strings", "bc", "dc",
		"expr", "cal", "tput", "clear", "tac", "rev", "paste", "fmt", "fold", "expand", "unexpand", "shuf",
		"numfmt", "iconv", "zcat", "zless", "zgrep", "lzcat", "xzcat", "jq", "yq", "awk", "gawk", "mawk",
		"sed", "cd", "pushd", "popd", "dirs", "exit", "return", "break", "continue", "shift", "wait", "jobs",
		"help", "caller", "read", "mapfile", "readarray", "let", "shopt", "umask", "command", "builtin",
		"hash", "history", "fc", "enable", "trap", "export", "declare", "local", "readonly", "typeset",
		"nameref", "set", "unset", "alias", "unalias", "ulimit", "mount", "ifconfig", "route", "iptables",
		"ip6tables", "ebtables", "arptables", "nft", "ufw", "firewall-cmd", "crontab", "apt", "apt-get",
		"apt-cache", "apt-mark", "dpkg", "dnf", "yum", "zypper", "pacman", "apk", "brew", "snap", "rpm",
		"npm", "pnpm", "yarn", "pip", "pip3", "pipx", "gem", "cargo", "go", "sysctl", "hostnamectl",
		"timedatectl", "localectl", "loginctl", "kill", "dig", "nslookup", "host", "whois", "ping", "ping6",
		"traceroute", "tracepath", "mtr", "ssh-keygen", "openssl", "mktemp", "sudo", "sudoedit", "su",
		"doas", "pkexec", "run0", "runuser", "login", "strace", "ltrace", "gdb", "xargs", "watch",
		"parallel", "sh", "bash", "zsh", "dash", "ksh", "ksh93", "mksh", "ash", "csh", "tcsh", "fish",
		"busybox", "eval", "source", ".", "python", "python2", "python3", "perl", "ruby", "node", "nodejs",
		"php", "lua", "luajit", "R", "Rscript", "octave", "matlab", "powershell", "pwsh", "tclsh", "wish",
		"expect", "ansible", "ansible-playbook", "ansible-pull", "puppet", "chef", "salt", "salt-call",
		"terraform", "packer", "vagrant", "make", "cmake", "ninja", "bazel", "buck", "gradle", "mvn", "ant",
		"sbt", "meson", "scons", "gcc", "g++", "cc", "c++", "clang", "clang++", "rustc", "javac",
		"xcodebuild", "msbuild", "chrt", "ionice", "timeout", "flock", "taskset", "nice", "nohup", "setsid",
		"exec", "reboot", "halt", "poweroff", "kexec", "shutdown", "userdel", "groupdel", "passwd",
		"chpasswd", "usermod", "visudo", "vipw", "vigr", "pwunconv", "grpunconv", "useradd", "groupadd",
		"groupmod", "adduser", "addgroup", "deluser", "delgroup", "chage", "chsh", "chfn", "gpasswd",
		"newusers", "curl", "wget", "nc", "ncat", "netcat", "socat", "ssh", "scp", "sftp", "rsync", "ftp",
		"ftps", "lftp", "tftp", "telnet", "nmap", "ssh-copy-id", "http", "https", "httpie", "mosh",
		"tcpdump", "zmap", "masscan", "iperf", "iperf3", "sshpass", "nc.openbsd", "nc.traditional",
		"docker", "podman", "nerdctl", "ctr", "crictl", "chroot", "setpriv", "capsh", "unshare", "nsenter",
		"machinectl", "swapon", "swapoff", "losetup", "chkconfig", "update-rc.d", "insmod", "rmmod",
		"modprobe", "chcon", "restorecon", "semanage", "setenforce", "authconfig", "dpkg-reconfigure",
		"update-ca-certificates", "update-grub", "grub-install", "grub-mkconfig", "update-initramfs",
		"mkinitramfs", "dracut", "hwclock", "depmod", "systemd-tmpfiles", "update-alternatives", "openrc",
		"rc-service", "rc-update", "mkinitcpio", "pvcreate", "pvremove", "vgcreate", "vgremove", "vgextend",
		"vgreduce", "lvcreate", "lvremove", "lvextend", "lvreduce", "cryptsetup", "zpool", "zfs", "btrfs",
		"mdadm", "diskutil", "partx", "kpartx", "iptables-restore", "ip6tables-restore", "iptables-save",
		"ip6tables-save", "mkswap", "fsck", "e2fsck", "e2label", "tune2fs", "xfs_admin", "fatlabel",
		"ntfslabel", "fio", "badblocks", "hdparm", "sdparm", "smartctl", "nvme", "sg_format", "sg_dd",
		"umount", "init", "telinit", "rm", "rmdir", "unlink", "mv", "cp", "ln", "install", "mkdir", "touch",
		"truncate", "tee", "patch", "shred", "chmod", "chown", "chgrp", "chattr", "setfacl", "setcap",
		"dd", "cpio", "split", "mkfifo", "mknod", "vim", "vi", "nano", "emacs", "ed", "micro", "helix",
		"gzip", "gunzip", "zip", "unzip", "bzip2", "bunzip2", "xz", "unxz", "zstd", "unzstd", "7z", "7za",
		"rar", "unrar", "rename", "tar", "ldconfig", "objcopy", "strip", "ssh-add", "mysql", "mysqldump",
		"mariadb", "mysqladmin", "psql", "pg_dump", "redis-cli", "mongo", "mongosh", "gpg", "virsh",
		"aws", "az", "gcloud", "oc", "istioctl", "helmfile", "flux", "argocd", "consul", "nomad", "vault",
		"etcdctl", "kafka-console-consumer", "kafka-console-producer", "kcat", "composer", "cabal",
		"stack", "dotnet", "nuget", "conda", "mamba", "port", "emerge", "nix-env", "nix", "hg", "svn")

	// Critical: destructive, power, account.
	add(r, crit(ReasonPowerControl), "shutdown", "reboot", "halt", "poweroff", "kexec")
	add(r, crit(ReasonAccountManagement), "userdel", "groupdel", "passwd", "chpasswd", "usermod", "visudo",
		"vipw", "vigr", "pwunconv", "grpunconv")
	add(r, crit(ReasonDestructive), "mkswap", "pvremove", "vgremove", "lvremove", "cryptsetup", "zpool",
		"zfs", "btrfs", "mdadm", "kpartx")

	// High: privilege, network, interpreters, control planes.
	add(r, high(ReasonPrivilegeEscalation), "sudo", "sudoedit", "su", "doas", "pkexec", "run0", "runuser",
		"login", "chroot", "setpriv", "capsh", "unshare", "nsenter", "machinectl")
	add(r, high(ReasonNetwork), "curl", "wget", "nc", "ncat", "netcat", "socat", "ssh", "scp", "sftp",
		"rsync", "ftp", "ftps", "lftp", "tftp", "telnet", "nmap", "ssh-copy-id", "http", "https", "httpie",
		"mosh", "tcpdump", "zmap", "masscan", "iperf", "iperf3", "sshpass", "nc.openbsd", "nc.traditional")
	add(r, high(ReasonInterpreter), "sh", "bash", "zsh", "dash", "ksh", "ksh93", "mksh", "ash", "csh",
		"tcsh", "fish", "busybox", "eval", "source", ".", "python", "python2", "python3", "perl", "ruby",
		"node", "nodejs", "php", "lua", "luajit", "R", "Rscript", "octave", "matlab", "powershell", "pwsh",
		"tclsh", "wish", "expect", "xargs", "watch", "parallel", "strace", "ltrace", "gdb")
	add(r, high(ReasonBuild), "make", "cmake", "ninja", "bazel", "buck", "gradle", "mvn", "ant", "sbt",
		"meson", "scons", "gcc", "g++", "cc", "c++", "clang", "clang++", "rustc", "javac", "xcodebuild",
		"msbuild")
	add(r, high(ReasonSystemChange), "umount", "swapon", "swapoff", "losetup", "chkconfig", "update-rc.d",
		"insmod", "rmmod", "modprobe", "chcon", "restorecon", "semanage", "setenforce", "authconfig",
		"dpkg-reconfigure", "update-ca-certificates", "update-grub", "grub-install", "grub-mkconfig",
		"update-initramfs", "mkinitramfs", "dracut", "hwclock", "depmod", "systemd-tmpfiles",
		"update-alternatives", "openrc", "rc-service", "rc-update", "mkinitcpio", "iptables-restore",
		"ip6tables-restore", "partx", "fio", "badblocks", "hdparm", "sdparm", "smartctl", "nvme",
		"sg_format", "sg_dd", "diskutil", "fsck", "e2fsck", "tune2fs", "sgdisk", "virsh",
		"ansible", "ansible-playbook", "ansible-pull", "puppet", "chef", "salt", "salt-call",
		"terraform", "packer", "vagrant")
	add(r, high(ReasonProcessControl), "pkill", "killall", "skill", "snice", "xkill")
	add(r, high(ReasonAccountManagement), "useradd", "groupadd", "groupmod", "adduser", "addgroup",
		"deluser", "delgroup", "chage", "chsh", "chfn", "gpasswd", "newusers")
	add(r, high(ReasonContainerControl), "nerdctl", "ctr", "crictl", "docker-compose", "podman-compose")
	add(r, high(ReasonPackageManager), "composer", "cabal", "stack", "dotnet", "nuget", "conda", "mamba",
		"port", "emerge", "nix-env", "nix")
	add(r, med(ReasonFileMutation), "mv", "cp", "mkdir", "touch", "chmod", "chown", "chgrp", "ln",
		"truncate", "tee", "rmdir", "unlink", "install", "patch", "shred", "chattr", "setfacl", "setcap",
		"rename", "mkfifo", "mknod", "gzip", "gunzip", "zip", "unzip", "bzip2", "bunzip2", "xz", "unxz",
		"zstd", "unzstd", "7z", "7za", "rar", "unrar", "cpio", "split", "objcopy", "strip", "vim", "vi",
		"nano", "emacs", "ed", "micro", "helix", "ssh-keygen", "ssh-add", "mysql", "mysqldump", "mariadb",
		"mysqladmin", "psql", "pg_dump", "redis-cli", "mongo", "mongosh", "gpg", "hg", "svn", "ldconfig",
		"openssl", "objcopy")
	add(r, med(ReasonEnvAssignment), "export", "declare", "local", "readonly", "typeset", "nameref", "set",
		"unset", "alias", "unalias", "trap", "shopt", "umask", "ulimit", "enable", "fc", "hash", "history")
	add(r, med(ReasonNetwork), "dig", "nslookup", "host", "whois", "ping", "ping6", "traceroute",
		"tracepath", "mtr")

	// Argument-sensitive rules.
	r["rm"] = cmdRule{RiskMedium, ReasonFileMutation, checkRm}
	r["chmod"] = cmdRule{RiskMedium, ReasonFileMutation, checkChmod}
	r["chown"] = cmdRule{RiskMedium, ReasonFileMutation, checkChown}
	r["chgrp"] = cmdRule{RiskMedium, ReasonFileMutation, checkChown}
	r["dd"] = cmdRule{RiskMedium, ReasonFileMutation, checkDd}
	r["sed"] = cmdRule{RiskMedium, ReasonFileMutation, checkSed}
	r["tar"] = cmdRule{RiskMedium, ReasonFileMutation, checkTar}
	r["find"] = cmdRule{RiskLow, "", checkFind}
	r["git"] = cmdRule{RiskMedium, ReasonFileMutation, checkGit}
	r["systemctl"] = cmdRule{RiskHigh, ReasonServiceControl, checkSystemctl}
	r["service"] = cmdRule{RiskHigh, ReasonServiceControl, checkService}
	r["journalctl"] = cmdRule{RiskLow, "", checkJournalctl}
	r["docker"] = cmdRule{RiskHigh, ReasonContainerControl, checkDocker}
	r["podman"] = cmdRule{RiskHigh, ReasonContainerControl, checkDocker}
	r["docker-compose"] = cmdRule{RiskHigh, ReasonContainerControl, checkDocker}
	r["podman-compose"] = cmdRule{RiskHigh, ReasonContainerControl, checkDocker}
	r["kubectl"] = cmdRule{RiskHigh, ReasonK8sWrite, checkKubectl}
	r["helm"] = cmdRule{RiskHigh, ReasonK8sWrite, checkHelm}
	r["minikube"] = cmdRule{RiskHigh, ReasonContainerControl, checkMinikube}
	r["apt"] = cmdRule{RiskMedium, ReasonPackageManager, checkApt}
	r["apt-get"] = cmdRule{RiskMedium, ReasonPackageManager, checkApt}
	r["apt-cache"] = cmdRule{RiskLow, "", checkApt}
	r["apt-mark"] = cmdRule{RiskMedium, ReasonPackageManager, checkAptMark}
	r["apt-key"] = cmdRule{RiskHigh, ReasonPackageManager, nil}
	r["dpkg"] = cmdRule{RiskMedium, ReasonPackageManager, checkDpkg}
	r["dnf"] = cmdRule{RiskMedium, ReasonPackageManager, checkDnf}
	r["yum"] = cmdRule{RiskMedium, ReasonPackageManager, checkDnf}
	r["zypper"] = cmdRule{RiskMedium, ReasonPackageManager, checkZypper}
	r["pacman"] = cmdRule{RiskMedium, ReasonPackageManager, checkPacman}
	r["apk"] = cmdRule{RiskMedium, ReasonPackageManager, checkApk}
	r["brew"] = cmdRule{RiskMedium, ReasonPackageManager, checkBrew}
	r["snap"] = cmdRule{RiskMedium, ReasonPackageManager, checkSnap}
	r["rpm"] = cmdRule{RiskMedium, ReasonPackageManager, checkRpm}
	r["npm"] = cmdRule{RiskMedium, ReasonPackageManager, checkNpm}
	r["pnpm"] = cmdRule{RiskMedium, ReasonPackageManager, checkNpm}
	r["yarn"] = cmdRule{RiskMedium, ReasonPackageManager, checkNpm}
	r["pip"] = cmdRule{RiskMedium, ReasonPackageManager, checkPip}
	r["pip3"] = cmdRule{RiskMedium, ReasonPackageManager, checkPip}
	r["pipx"] = cmdRule{RiskMedium, ReasonPackageManager, checkPip}
	r["gem"] = cmdRule{RiskMedium, ReasonPackageManager, checkGem}
	r["cargo"] = cmdRule{RiskMedium, ReasonPackageManager, checkCargo}
	r["go"] = cmdRule{RiskMedium, ReasonBuild, checkGo}
	r["ip"] = cmdRule{RiskHigh, ReasonSystemChange, checkIP}
	r["mount"] = cmdRule{RiskHigh, ReasonSystemChange, checkMount}
	r["sysctl"] = cmdRule{RiskHigh, ReasonSystemChange, checkSysctl}
	r["hostnamectl"] = cmdRule{RiskHigh, ReasonSystemChange, checkHostnamectl}
	r["timedatectl"] = cmdRule{RiskHigh, ReasonSystemChange, checkTimedatectl}
	r["localectl"] = cmdRule{RiskHigh, ReasonSystemChange, checkLocalectl}
	r["loginctl"] = cmdRule{RiskHigh, ReasonSystemChange, checkLoginctl}
	r["ifconfig"] = cmdRule{RiskHigh, ReasonSystemChange, checkIfconfig}
	r["route"] = cmdRule{RiskHigh, ReasonSystemChange, checkIfconfig}
	r["iptables"] = cmdRule{RiskHigh, ReasonSystemChange, checkIptables}
	r["ip6tables"] = cmdRule{RiskHigh, ReasonSystemChange, checkIptables}
	r["ebtables"] = cmdRule{RiskHigh, ReasonSystemChange, checkIptables}
	r["arptables"] = cmdRule{RiskHigh, ReasonSystemChange, checkIptables}
	r["nft"] = cmdRule{RiskHigh, ReasonSystemChange, checkNft}
	r["ufw"] = cmdRule{RiskHigh, ReasonSystemChange, checkUfw}
	r["firewall-cmd"] = cmdRule{RiskHigh, ReasonSystemChange, checkFirewallCmd}
	r["init"] = cmdRule{RiskHigh, ReasonSystemChange, checkInit}
	r["telinit"] = cmdRule{RiskHigh, ReasonSystemChange, checkInit}
	r["crontab"] = cmdRule{RiskMedium, ReasonFileMutation, checkCrontab}
	r["date"] = cmdRule{RiskLow, "", checkDate}
	r["kill"] = cmdRule{RiskHigh, ReasonProcessControl, checkKill}
	r["hostname"] = cmdRule{RiskHigh, ReasonSystemChange, checkHostname}
	r["sudo"] = cmdRule{RiskHigh, ReasonPrivilegeEscalation, nil}
	r["sudoedit"] = cmdRule{RiskHigh, ReasonPrivilegeEscalation, nil}
	r["su"] = cmdRule{RiskHigh, ReasonPrivilegeEscalation, nil}
	return r
}

// classify applies the tables to a command name and its literal arguments.
func classify(name string, argv []string) (Risk, string) {
	if name == "" {
		return RiskMedium, ReasonUnknownCommand
	}
	rule, ok := rules[name]
	if !ok {
		for _, p := range prefixRules {
			if strings.HasPrefix(name, p.prefix) {
				rule, ok = p.rule, true
				break
			}
		}
	}
	if !ok {
		return RiskMedium, ReasonUnknownCommand
	}
	if envBuiltins[name] && len(argv) == 0 {
		// "export", "umask" or "set" without arguments only read state.
		return RiskLow, ""
	}
	risk, reason := rule.risk, rule.reason
	if rule.check != nil {
		if r2, reason2, applies := rule.check(argv); applies {
			risk, reason = r2, reason2
		}
	}
	if risk.rank() < RiskCritical.rank() && mutationCommands[name] {
		if targetRisk, targetReason := targetRisk(argv); targetRisk.rank() > risk.rank() {
			risk, reason = targetRisk, targetReason
		}
	}
	return risk, reason
}

// targetRisk inspects the operands of a mutating command.
func targetRisk(argv []string) (Risk, string) {
	for _, t := range operands(argv) {
		p := normalizePath(t)
		if isDeviceTarget(p) {
			return RiskCritical, ReasonDeviceWrite
		}
		if isSensitiveEtc(p) {
			return RiskCritical, ReasonDestructive
		}
	}
	for _, t := range operands(argv) {
		if isUnder(normalizePath(t), "/etc", "/boot") {
			return RiskHigh, ReasonSystemConfig
		}
	}
	return RiskLow, ""
}

// --- helpers -----------------------------------------------------------------

func operands(argv []string) []string {
	out := []string{}
	afterDash := false
	for _, a := range argv {
		if afterDash {
			out = append(out, a)
			continue
		}
		if a == "--" {
			afterDash = true
			continue
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			continue
		}
		out = append(out, a)
	}
	return out
}

func hasShort(argv []string, c byte) bool {
	for _, a := range argv {
		if strings.HasPrefix(a, "--") || len(a) < 2 {
			continue
		}
		if a[0] == '-' && strings.IndexByte(a[1:], c) >= 0 {
			return true
		}
	}
	return false
}

func hasLong(argv []string, name string) bool {
	for _, a := range argv {
		if a == "--"+name || strings.HasPrefix(a, "--"+name+"=") {
			return true
		}
	}
	return false
}

// verb returns the first non-option argument after skipping leading options
// that take a separate value (skipping is best effort and fails closed).
func verb(argv []string, valueOptions map[string]bool, shortWithValue string) string {
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		if a == "--" {
			if i+1 < len(argv) {
				return argv[i+1]
			}
			return ""
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			return a
		}
		if strings.HasPrefix(a, "--") {
			name, _, hasVal := splitLong(a)
			if valueOptions[name] && !hasVal {
				i++
			}
			continue
		}
		body := a[1:]
		for k := 0; k < len(body); k++ {
			if strings.IndexByte(shortWithValue, body[k]) >= 0 {
				if k+1 >= len(body) {
					i++
				}
				break
			}
		}
	}
	return ""
}

// normalizePath collapses slashes and dot components; ~ and $HOME are kept as
// "~" so that home targets can be matched without resolving them.
func normalizePath(p string) string {
	if p == "$HOME" || p == "${HOME}" {
		return "~"
	}
	if strings.HasPrefix(p, "$HOME/") {
		p = "~/" + p[6:]
	}
	if strings.HasPrefix(p, "${HOME}/") {
		p = "~/" + p[8:]
	}
	if strings.HasPrefix(p, "~") {
		return cleanPath(p)
	}
	abs := strings.HasPrefix(p, "/")
	parts := []string{}
	for _, seg := range strings.Split(p, "/") {
		switch seg {
		case "", ".":
			continue
		case "..":
			if len(parts) > 0 && parts[len(parts)-1] != ".." {
				parts = parts[:len(parts)-1]
			} else if !abs {
				parts = append(parts, seg)
			}
		default:
			parts = append(parts, seg)
		}
	}
	out := strings.Join(parts, "/")
	if abs {
		out = "/" + out
	}
	return out
}

func cleanPath(p string) string {
	p = strings.TrimPrefix(p, "~")
	if p == "" {
		return "~"
	}
	return "~" + normalizePath(p)
}

func isUnder(p string, dirs ...string) bool {
	for _, d := range dirs {
		if p == d || strings.HasPrefix(p, d+"/") {
			return true
		}
	}
	return false
}

// rootLevelDirs are directories whose recursive deletion or ownership change
// is treated as system destruction, including anything below them.
var rootLevelDirs = []string{
	"/", "/bin", "/boot", "/dev", "/etc", "/home", "/lib", "/lib32", "/lib64", "/libx32", "/proc",
	"/root", "/run", "/sbin", "/sys", "/usr", "/var/log",
}

// looseRootDirs are directories where only the directory itself or its
// direct children (dir/*) count as root-level targets.
var looseRootDirs = []string{"/var", "/opt", "/srv", "/media", "/mnt"}

var safeDevices = map[string]bool{
	"/dev/null": true, "/dev/zero": true, "/dev/full": true, "/dev/random": true, "/dev/urandom": true,
	"/dev/tty": true, "/dev/console": true, "/dev/stdin": true, "/dev/stdout": true, "/dev/stderr": true,
	"/dev/fd": true, "/dev/ptmx": true, "/dev/pts": true,
}

func isSensitiveEtc(p string) bool {
	switch p {
	case "/etc/passwd", "/etc/shadow", "/etc/sudoers", "/etc/group", "/etc/gshadow", "/etc/sudoers.d",
		"/etc/pam.conf", "/etc/security/access.conf":
		return true
	}
	return strings.HasPrefix(p, "/etc/sudoers.d/") || strings.HasPrefix(p, "/etc/pam.d/")
}

func isDeviceTarget(p string) bool {
	if !strings.HasPrefix(p, "/dev/") || strings.Contains(p, "/tcp/") || strings.Contains(p, "/udp/") {
		return false
	}
	return !safeDevices[p]
}

func isRootLevelTarget(p string) bool {
	if p == "" {
		return false
	}
	if p == "~" || strings.HasPrefix(p, "~/") || p == "*" || p == "/*" {
		return true
	}
	if strings.HasPrefix(p, "/") {
		for _, d := range rootLevelDirs {
			if isUnder(p, d) {
				return true
			}
		}
		for _, d := range looseRootDirs {
			if p == d || p == d+"/*" {
				return true
			}
		}
	}
	return false
}

// --- argument checks ---------------------------------------------------------

func checkRm(argv []string) (Risk, string, bool) {
	for _, t := range operands(argv) {
		if isRootLevelTarget(normalizePath(t)) {
			return RiskCritical, ReasonDestructive, true
		}
	}
	return RiskMedium, ReasonFileMutation, false
}

func checkChmod(argv []string) (Risk, string, bool) {
	recursive := hasShort(argv, 'R') || hasLong(argv, "recursive")
	ops := operands(argv)
	if len(ops) < 2 {
		return RiskMedium, ReasonFileMutation, false
	}
	for _, t := range ops[1:] {
		p := normalizePath(t)
		if isRootLevelTarget(p) && recursive {
			return RiskCritical, ReasonDestructive, true
		}
		if isRootLevelTarget(p) {
			return RiskHigh, ReasonSystemConfig, true
		}
	}
	return RiskMedium, ReasonFileMutation, false
}

func checkChown(argv []string) (Risk, string, bool) {
	recursive := hasShort(argv, 'R') || hasLong(argv, "recursive")
	ops := operands(argv)
	if len(ops) < 2 {
		return RiskMedium, ReasonFileMutation, false
	}
	for _, t := range ops[1:] {
		p := normalizePath(t)
		if isRootLevelTarget(p) && recursive {
			return RiskCritical, ReasonDestructive, true
		}
		if isRootLevelTarget(p) {
			return RiskHigh, ReasonSystemConfig, true
		}
	}
	return RiskMedium, ReasonFileMutation, false
}

func checkDd(argv []string) (Risk, string, bool) {
	for _, a := range argv {
		if strings.HasPrefix(a, "of=") {
			p := normalizePath(a[3:])
			if isDeviceTarget(p) {
				return RiskCritical, ReasonDeviceWrite, true
			}
		}
	}
	return RiskMedium, ReasonFileMutation, false
}

func checkSed(argv []string) (Risk, string, bool) {
	inPlace := false
	scriptSeen := false
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "--":
			continue
		case strings.HasPrefix(a, "--"):
			switch {
			case a == "--in-place" || strings.HasPrefix(a, "--in-place="):
				inPlace = true
			case a == "--expression" || a == "--file" || strings.HasPrefix(a, "--expression=") ||
				strings.HasPrefix(a, "--file="):
				scriptSeen = true
				if !strings.Contains(a, "=") && i+1 < len(argv) {
					i++
				}
			}
			continue
		case strings.HasPrefix(a, "-") && a != "-":
			body := a[1:]
			for k := 0; k < len(body); k++ {
				switch body[k] {
				case 'i':
					inPlace = true
				case 'e', 'f':
					scriptSeen = true
					if k+1 >= len(body) && i+1 < len(argv) {
						i++
					}
					k = len(body)
				case 'l':
					if k+1 >= len(body) && i+1 < len(argv) {
						i++
					}
					k = len(body)
				}
			}
			continue
		}
		if scriptSeen {
			if inPlace && isUnder(normalizePath(a), "/etc") {
				return RiskCritical, ReasonDestructive, true
			}
			continue
		}
		scriptSeen = true
	}
	if !inPlace {
		return RiskLow, "", true
	}
	return RiskMedium, ReasonFileMutation, false
}

func checkTar(argv []string) (Risk, string, bool) {
	extract := false
	list := false
	absTarget := false
	absNames := false
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		if strings.HasPrefix(a, "--") {
			switch {
			case a == "--extract" || a == "--get":
				extract = true
			case a == "--list":
				list = true
			case strings.HasPrefix(a, "--directory="):
				absTarget = absTarget || strings.HasPrefix(a[12:], "/")
			case a == "--absolute-names":
				absNames = true
			}
			continue
		}
		if !strings.HasPrefix(a, "-") {
			continue
		}
		body := a[1:]
		for k := 0; k < len(body); k++ {
			switch body[k] {
			case 'x':
				extract = true
			case 't':
				list = true
			case 'P':
				absNames = true
			case 'C':
				var dir string
				if rest := body[k+1:]; rest != "" {
					dir = rest
					k = len(body)
				} else if i+1 < len(argv) {
					i++
					dir = argv[i]
				}
				absTarget = absTarget || strings.HasPrefix(dir, "/")
			case 'f':
				if k+1 >= len(body) && i+1 < len(argv) {
					i++
				}
				k = len(body)
			}
		}
	}
	if extract && (absTarget || absNames) {
		return RiskHigh, ReasonExtract, true
	}
	if list && !extract {
		return RiskLow, "", true
	}
	return RiskMedium, ReasonFileMutation, false
}

// destructiveExecutors are commands that destroy data when find runs them.
var destructiveExecutors = map[string]bool{
	"rm": true, "rmdir": true, "shred": true, "dd": true, "truncate": true, "mv": true, "chmod": true,
	"chown": true, "chgrp": true, "find": true,
}

func checkFind(argv []string) (Risk, string, bool) {
	for i, a := range argv {
		switch a {
		case "-exec", "-execdir", "-ok", "-okdir":
			if i+1 < len(argv) {
				if destructiveExecutors[argv[i+1]] || strings.HasPrefix(argv[i+1], "mkfs") {
					return RiskHigh, ReasonDestructive, true
				}
			}
			return RiskHigh, ReasonInterpreter, true
		case "-delete", "-fprint", "-fprint0", "-fprintf", "-fls":
			return RiskHigh, ReasonDestructive, true
		}
	}
	return RiskLow, "", false
}

var gitReadVerbs = map[string]bool{
	"status": true, "log": true, "diff": true, "show": true, "blame": true, "shortlog": true,
	"describe": true, "rev-parse": true, "ls-files": true, "ls-tree": true, "cat-file": true, "grep": true,
	"name-rev": true, "show-ref": true, "symbolic-ref": true, "for-each-ref": true, "version": true,
	"annotate": true, "merge-base": true, "rev-list": true, "count-objects": true, "verify-pack": true,
	"verify-commit": true, "whatchanged": true, "range-diff": true, "cherry": true, "help": true,
}

func checkGit(argv []string) (Risk, string, bool) {
	sub := verb(argv, map[string]bool{"git-dir": true, "work-tree": true, "namespace": true,
		"exec-path": true, "super-prefix": true, "config-env": true, "c": true, "C": true}, "cC")
	switch {
	case gitReadVerbs[sub]:
		return RiskLow, "", true
	case sub == "push":
		return RiskHigh, ReasonVCSWrite, true
	case sub == "clone" || sub == "fetch" || sub == "pull" || sub == "submodule" || sub == "ls-remote" || sub == "archive":
		return RiskHigh, ReasonNetwork, true
	case sub == "branch" || sub == "tag" || sub == "remote":
		for _, a := range argv {
			switch a {
			case "-d", "-D", "-m", "-M", "--delete", "--move", "--rename", "-f", "--force":
				return RiskHigh, ReasonVCSWrite, true
			}
		}
		return RiskLow, "", true
	}
	return RiskMedium, ReasonFileMutation, false
}

var systemctlReadVerbs = map[string]bool{
	"status": true, "show": true, "list-units": true, "list-unit-files": true, "list-sockets": true,
	"list-timers": true, "list-jobs": true, "list-dependencies": true, "list-machines": true,
	"is-active": true, "is-enabled": true, "is-failed": true, "is-system-running": true, "cat": true,
	"help": true, "get-property": true, "show-environment": true, "dump": true,
}

var systemctlPowerVerbs = map[string]bool{
	"poweroff": true, "reboot": true, "halt": true, "kexec": true, "suspend": true, "hibernate": true,
	"hybrid-sleep": true, "suspend-then-hibernate": true, "rescue": true, "emergency": true, "soft-reboot": true,
}

func checkSystemctl(argv []string) (Risk, string, bool) {
	v := verb(argv, map[string]bool{"host": true, "machine": true, "type": true, "state": true, "root": true,
		"runtime": true, "no-pager": false}, "HMnprtoT")
	switch {
	case v == "":
		return RiskHigh, ReasonServiceControl, true
	case systemctlPowerVerbs[v]:
		return RiskCritical, ReasonPowerControl, true
	case systemctlReadVerbs[v]:
		return RiskLow, "", true
	}
	return RiskHigh, ReasonServiceControl, true
}

func checkService(argv []string) (Risk, string, bool) {
	ops := operands(argv)
	if len(ops) > 0 && (ops[len(ops)-1] == "status" || ops[0] == "--status-all") {
		return RiskLow, "", true
	}
	return RiskHigh, ReasonServiceControl, true
}

func checkJournalctl(argv []string) (Risk, string, bool) {
	for _, a := range argv {
		if strings.HasPrefix(a, "--vacuum") || a == "--rotate" || a == "--flush" || a == "--sync" {
			return RiskHigh, ReasonDestructive, true
		}
	}
	return RiskLow, "", false
}

var dockerReadVerbs = map[string]bool{
	"ps": true, "images": true, "logs": true, "inspect": true, "stats": true, "top": true, "version": true,
	"info": true, "search": true, "events": true, "port": true, "diff": true, "history": true, "wait": true,
}

func checkDocker(argv []string) (Risk, string, bool) {
	v := verb(argv, map[string]bool{"host": true, "context": true, "config": true, "log-level": true,
		"mirror": true, "tlscacert": true, "tlscert": true, "tlskey": true, "identity": true}, "HcDl")
	switch {
	case v == "":
		return RiskHigh, ReasonContainerControl, true
	case v == "exec" || v == "run" || v == "attach":
		return RiskHigh, ReasonContainerExec, true
	case v == "login" || v == "logout" || v == "pull" || v == "push" || v == "search":
		return RiskHigh, ReasonNetwork, true
	case v == "image" || v == "container" || v == "system" || v == "network" || v == "volume" || v == "context" || v == "plugin" || v == "secret" || v == "config" || v == "node" || v == "service" || v == "stack" || v == "swarm":
		sub := verbAfter(argv, v)
		if strings.HasPrefix(sub, "ls") || sub == "inspect" || sub == "top" || sub == "logs" || sub == "stats" || sub == "port" || sub == "diff" || sub == "history" || sub == "df" || sub == "events" || sub == "info" || sub == "show" {
			return RiskLow, "", true
		}
		return RiskHigh, ReasonContainerControl, true
	case v == "compose":
		sub := verbAfter(argv, v)
		if sub == "ls" || sub == "ps" || sub == "config" || sub == "images" || sub == "logs" || sub == "version" {
			return RiskLow, "", true
		}
		return RiskHigh, ReasonContainerControl, true
	case dockerReadVerbs[v]:
		return RiskLow, "", true
	}
	return RiskHigh, ReasonContainerControl, true
}

// verbAfter returns the first non-option argument after the given verb.
func verbAfter(argv []string, verb string) string {
	seen := false
	for _, a := range argv {
		if seen && !strings.HasPrefix(a, "-") {
			return a
		}
		if a == verb {
			seen = true
		}
	}
	return ""
}

var kubectlReadVerbs = map[string]bool{
	"get": true, "describe": true, "logs": true, "top": true, "explain": true, "api-resources": true,
	"api-versions": true, "cluster-info": true, "version": true, "events": true, "config": true, "auth": true,
}

func checkKubectl(argv []string) (Risk, string, bool) {
	v := verb(argv, map[string]bool{"namespace": true, "context": true, "server": true, "user": true,
		"cluster": true, "kubeconfig": true, "as": true, "as-group": true, "as-uid": true, "certificate-authority": true,
		"client-certificate": true, "client-key": true, "token": true, "tls-server-name": true, "cache-dir": true}, "nACus")
	if v == "" {
		return RiskHigh, ReasonK8sWrite, true
	}
	if kubectlReadVerbs[v] {
		if v == "config" && verbAfter(argv, "config") == "set" {
			return RiskHigh, ReasonK8sWrite, true
		}
		return RiskLow, "", true
	}
	// exec, attach, port-forward, cp, proxy and every mutating verb
	return RiskHigh, ReasonK8sWrite, true
}

var helmReadVerbs = map[string]bool{
	"list": true, "status": true, "show": true, "get": true, "template": true, "lint": true, "search": true,
	"version": true, "env": true, "plugin": true, "history": true, "dependency": true,
}

func checkHelm(argv []string) (Risk, string, bool) {
	v := verb(argv, map[string]bool{"namespace": true, "kube-context": true, "kubeconfig": true}, "nN")
	if v == "" || !helmReadVerbs[v] {
		return RiskHigh, ReasonK8sWrite, true
	}
	return RiskLow, "", true
}

var minikubeReadVerbs = map[string]bool{
	"status": true, "version": true, "ip": true, "dashboard": true, "profile": true, "list": true, "logs": true,
	"kubectl": true, "ssh-host": true, "addons": true,
}

func checkMinikube(argv []string) (Risk, string, bool) {
	v := verb(argv, nil, "p")
	if v == "" || !minikubeReadVerbs[v] {
		return RiskHigh, ReasonContainerControl, true
	}
	return RiskLow, "", true
}

var aptWriteVerbs = map[string]bool{
	"install": true, "remove": true, "purge": true, "autoremove": true, "upgrade": true, "dist-upgrade": true,
	"full-upgrade": true, "update": true, "add-repository": true, "edit-sources": true, "build-dep": true,
	"source": true, "build": true, "satisfy": true, "reinstall": true, "change-selection": true, "markauto": true,
	"unmarkauto": true, "hold": true, "unhold": true, "clean": true, "autoclean": true,
	"markmanual": true, "unmarkmanual": true,
}

var aptReadVerbs = map[string]bool{
	"list": true, "search": true, "show": true, "policy": true, "depends": true, "rdepends": true,
	"showsrc": true, "changelog": true, "help": true, "moo": true, "cache": true, "pkgnames": true,
	"unmet": true, "showpkg": true, "stats": true, "dump": true, "dumpavail": true, "gencaches": true,
	"showauto": true, "markauto": true, "unmarkauto": true, "markmanual": true, "unmarkmanual": true, "xvcg": true,
}

func checkApt(argv []string) (Risk, string, bool) {
	v := verb(argv, map[string]bool{"option": true, "target-release": true, "default-release": true,
		"arch-only": false, "install-recommends": false}, "oO")
	switch {
	case aptWriteVerbs[v]:
		return RiskHigh, ReasonPackageManager, true
	case aptReadVerbs[v]:
		return RiskLow, "", true
	}
	return RiskMedium, ReasonPackageManager, false
}

func checkAptMark(argv []string) (Risk, string, bool) {
	v := verb(argv, nil, "")
	if v == "showmanual" || v == "showauto" {
		return RiskLow, "", true
	}
	return RiskMedium, ReasonPackageManager, false
}

func checkDpkg(argv []string) (Risk, string, bool) {
	for _, a := range argv {
		switch a {
		case "-i", "--install", "-r", "--remove", "-P", "--purge", "--configure", "--unpack", "--set-selections", "--merge-avail", "--update-avail", "--clear-selections", "--forget-old-unavail":
			return RiskHigh, ReasonPackageManager, true
		case "-l", "--list", "-L", "--listfiles", "-s", "--status", "-S", "--search", "--print-architecture", "--print-foreign-architectures", "--get-selections", "--audit", "--verify", "--compare-versions", "--assert-support-ends":
			return RiskLow, "", true
		case "-c", "--contents":
			return RiskLow, "", true
		}
	}
	return RiskMedium, ReasonPackageManager, false
}

var dnfWriteVerbs = map[string]bool{
	"install": true, "remove": true, "erase": true, "upgrade": true, "update": true, "autoremove": true,
	"reinstall": true, "distro-sync": true, "swap": true, "groupinstall": true, "group": true, "module": true,
	"config-manager": true, "makecache": true, "clean": true, "repolist": false, "upgrade-to": true,
	"system-upgrade": true, "offline": true, "offline-distrosync": true, "versionlock": true,
}

var dnfReadVerbs = map[string]bool{
	"list": true, "search": true, "info": true, "provides": true, "whatprovides": true, "repolist": true,
	"repoinfo": true, "check-update": true, "check": true, "repoquery": true, "history": true, "version": true,
	"groupinfo": true, "grouplist": true, "modulelist": true, "moduleinfo": true, "repo-list": true,
}
