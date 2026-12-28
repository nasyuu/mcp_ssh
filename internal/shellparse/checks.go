package shellparse

import "strings"

// mutationCommands write files; their operands are checked against devices,
// system files and configuration directories by targetRisk.
var mutationCommands = map[string]bool{
	"rm": true, "rmdir": true, "unlink": true, "mv": true, "cp": true, "ln": true, "install": true,
	"mkdir": true, "touch": true, "truncate": true, "tee": true, "patch": true, "shred": true, "chmod": true,
	"chown": true, "chgrp": true, "chattr": true, "setfacl": true, "setcap": true, "sed": true, "dd": true,
	"cpio": true, "split": true, "mkfifo": true, "mknod": true, "vim": true, "vi": true, "nano": true,
	"emacs": true, "ed": true, "micro": true, "helix": true, "gzip": true, "gunzip": true, "zip": true,
	"unzip": true, "bzip2": true, "bunzip2": true, "xz": true, "unxz": true, "zstd": true, "unzstd": true,
	"7z": true, "7za": true, "rar": true, "unrar": true, "rename": true, "tar": true, "rsync": true,
	"crontab": true,
}

func checkInit(argv []string) (Risk, string, bool) {
	switch verb(argv, nil, "") {
	case "0", "6":
		return RiskCritical, ReasonPowerControl, true
	}
	return RiskHigh, ReasonSystemChange, true
}

func checkCrontab(argv []string) (Risk, string, bool) {
	if hasShort(argv, 'r') || hasLong(argv, "remove") {
		return RiskCritical, ReasonDestructive, true
	}
	if hasShort(argv, 'l') || hasLong(argv, "list") {
		return RiskLow, "", true
	}
	return RiskMedium, ReasonFileMutation, false
}

func checkDate(argv []string) (Risk, string, bool) {
	if hasShort(argv, 's') || hasLong(argv, "set") {
		return RiskHigh, ReasonSystemChange, true
	}
	return RiskLow, "", false
}

func checkKill(argv []string) (Risk, string, bool) {
	if len(argv) > 0 && (argv[0] == "-l" || argv[0] == "--list") {
		return RiskLow, "", true
	}
	return RiskHigh, ReasonProcessControl, false
}

func checkHostname(argv []string) (Risk, string, bool) {
	if len(operands(argv)) == 0 {
		return RiskLow, "", true
	}
	return RiskHigh, ReasonSystemChange, false
}

// Argument checks for the risk tables. Each returns ok=true when it decides
// the risk; otherwise the table's base risk applies. They only inspect
// literal text and never resolve anything.

func checkDnf(argv []string) (Risk, string, bool) {
	v := verb(argv, map[string]bool{"installroot": true, "releasever": true, "setopt": true, "repo": true,
		"enablerepo": true, "disablerepo": true, "repoid": true, "arch": true, "forcearch": true,
		"color": true, "disableexcludes": true, "exclude": true, "excludepkgs": true}, "yqxRC")
	switch {
	case v == "":
		return RiskMedium, ReasonPackageManager, false
	case dnfWriteVerbs[v]:
		return RiskHigh, ReasonPackageManager, true
	case dnfReadVerbs[v]:
		return RiskLow, "", true
	}
	return RiskMedium, ReasonPackageManager, false
}

// ipReadVerbs are the only ip verbs that do not change state.
var ipReadVerbs = map[string]bool{"show": true, "list": true, "ls": true, "help": true, "get": true, "monitor": true}

var ipObjects = map[string]bool{
	"address": true, "addr": true, "a": true, "link": true, "l": true, "route": true, "r": true,
	"neighbour": true, "neighbor": true, "neigh": true, "n": true, "rule": true, "ru": true, "maddress": true,
	"maddr": true, "m": true, "mroute": true, "mr": true, "monitor": true, "mon": true, "netns": true,
	"ntable": true, "nt": true, "xfrm": true, "xf": true, "token": true, "l2tp": true, "macsec": true,
	"stats": true, "st": true, "vfio": true,
}

func checkIP(argv []string) (Risk, string, bool) {
	v := verb(argv, map[string]bool{"family": true, "4": false, "6": false, "0": false, "batch": true,
		"force": false, "brief": false, "human": false, "json": false, "pretty": false, "rc": false}, "fboN")
	if v == "" || ipReadVerbs[v] {
		return RiskLow, "", true
	}
	if ipObjects[v] {
		sub := verbAfter(argv, v)
		if sub == "" || ipReadVerbs[sub] {
			return RiskLow, "", true
		}
	}
	return RiskHigh, ReasonSystemChange, true
}

func checkMount(argv []string) (Risk, string, bool) {
	ops := operands(argv)
	if len(ops) == 0 || hasShort(argv, 'l') || hasLong(argv, "list") {
		return RiskLow, "", true
	}
	return RiskHigh, ReasonSystemChange, true
}

func checkSysctl(argv []string) (Risk, string, bool) {
	if len(operands(argv)) == 0 && !hasShort(argv, 'w') && !hasLong(argv, "write") && !hasLong(argv, "load") && !hasLong(argv, "system") {
		return RiskLow, "", true
	}
	return RiskHigh, ReasonSystemChange, true
}

func checkHostnamectl(argv []string) (Risk, string, bool) {
	v := verb(argv, nil, "")
	if v == "" || v == "status" {
		return RiskLow, "", true
	}
	return RiskHigh, ReasonSystemChange, true
}

var timedatectlReadVerbs = map[string]bool{"status": true, "list-timezones": true, "show-timesync": true, "timesync-status": true, "show": true}

func checkTimedatectl(argv []string) (Risk, string, bool) {
	v := verb(argv, nil, "")
	if timedatectlReadVerbs[v] {
		return RiskLow, "", true
	}
	return RiskHigh, ReasonSystemChange, true
}

func checkLocalectl(argv []string) (Risk, string, bool) {
	v := verb(argv, nil, "")
	if v == "" || v == "status" || v == "list-locales" || v == "list-keymaps" {
		return RiskLow, "", true
	}
	return RiskHigh, ReasonSystemChange, true
}

var loginctlReadVerbs = map[string]bool{
	"list-sessions": true, "session-status": true, "show-session": true, "show-user": true,
	"user-status": true, "seat-status": true, "list-users": true, "list-seats": true, "show-seat": true,
	"show": true, "show-inhibitors": true, "list-inhibitors": true,
}

func checkLoginctl(argv []string) (Risk, string, bool) {
	v := verb(argv, nil, "")
	if loginctlReadVerbs[v] {
		return RiskLow, "", true
	}
	return RiskHigh, ReasonSystemChange, true
}

// checkIfconfig covers ifconfig and route: bare invocation lists state.
func checkIfconfig(argv []string) (Risk, string, bool) {
	if len(operands(argv)) == 0 {
		return RiskLow, "", true
	}
	return RiskHigh, ReasonSystemChange, true
}

var iptablesMutatingLong = map[string]bool{
	"--append": true, "--insert": true, "--delete": true, "--replace": true, "--new-chain": true,
	"--delete-chain": true, "--flush": true, "--zero": true, "--policy": true, "--rename-chain": true,
	"--set-counters": true,
}

func checkIptables(argv []string) (Risk, string, bool) {
	for _, a := range argv {
		if iptablesMutatingLong[a] {
			return RiskHigh, ReasonSystemChange, true
		}
		if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsAny(a[1:], "AIDRFNXZE") {
			return RiskHigh, ReasonSystemChange, true
		}
		if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsAny(a[1:], "LS") {
			return RiskLow, "", true
		}
	}
	return RiskHigh, ReasonSystemChange, true
}

func checkNft(argv []string) (Risk, string, bool) {
	v := verb(argv, map[string]bool{"file": true, "set": true, "define": true, "stateless": false, "json": false}, "fDs")
	if v == "" || strings.HasPrefix(v, "list") || v == "describe" {
		if v == "" {
			// nft without a verb reads rules from stdin.
			return RiskHigh, ReasonSystemChange, true
		}
		return RiskLow, "", true
	}
	return RiskHigh, ReasonSystemChange, true
}

func checkUfw(argv []string) (Risk, string, bool) {
	v := verb(argv, nil, "")
	if v == "status" || v == "show" || v == "version" {
		return RiskLow, "", true
	}
	return RiskHigh, ReasonSystemChange, true
}

func checkFirewallCmd(argv []string) (Risk, string, bool) {
	if len(argv) == 0 {
		return RiskHigh, ReasonSystemChange, true
	}
	for _, a := range argv {
		if strings.HasPrefix(a, "--list") || strings.HasPrefix(a, "--get-") || strings.HasPrefix(a, "--query-") ||
			strings.HasPrefix(a, "--info-") || a == "--state" || a == "--version" || a == "--help" {
			return RiskLow, "", true
		}
	}
	return RiskHigh, ReasonSystemChange, true
}

var npmWriteVerbs = map[string]bool{
	"install": true, "i": true, "update": true, "up": true, "uninstall": true, "remove": true, "rm": true,
	"publish": true, "login": true, "adduser": true, "link": true, "ln": true, "unlink": true, "un": true,
	"cache": true, "set": true, "deprecate": true, "dist-tag": true, "owner": true, "team": true, "token": true,
	"profile": true, "hook": true, "org": true, "pack": true, "star": true,
}

var npmReadVerbs = map[string]bool{
	"ls": true, "list": true, "view": true, "v": true, "info": true, "search": true, "find": true,
	"outdated": true, "show": true, "root": true, "prefix": true, "bin": true, "folders": true,
	"help": true, "version": true, "docs": true, "repo": true, "bugs": true,
}

func checkNpm(argv []string) (Risk, string, bool) {
	v := verb(argv, map[string]bool{"prefix": true, "cache": true, "registry": true, "userconfig": true, "globalconfig": true}, "p")
	switch {
	case v == "":
		return RiskMedium, ReasonPackageManager, false
	case npmWriteVerbs[v]:
		return RiskHigh, ReasonPackageManager, true
	case npmReadVerbs[v]:
		return RiskLow, "", true
	}
	return RiskMedium, ReasonPackageManager, false
}

var pipWriteVerbs = map[string]bool{
	"install": true, "uninstall": true, "download": true, "wheel": true, "config": true, "hash": true,
	"freeze": false, "compile": true, "check": false, "search": false, "show": false, "list": false,
}

var pipReadVerbs = map[string]bool{"list": true, "show": true, "freeze": true, "check": true, "search": true, "help": true, "debug": true, "cache": true}

func checkPip(argv []string) (Risk, string, bool) {
	v := verb(argv, map[string]bool{"index-url": true, "extra-index-url": true, "proxy": true, "timeout": true,
		"exists-action": true, "trusted-host": true, "cert": true, "client-cert": true, "requirement": true,
		"constraint": true, "target": true, "prefix": true, "root": true, "src": true, "platform": true,
		"python-version": true, "implementation": true, "abi": true, "upgrade": false}, "rc")
	switch {
	case v == "":
		return RiskMedium, ReasonPackageManager, false
	case pipWriteVerbs[v]:
		return RiskHigh, ReasonPackageManager, true
	case pipReadVerbs[v]:
		return RiskLow, "", true
	}
	return RiskMedium, ReasonPackageManager, false
}

var gemWriteVerbs = map[string]bool{"install": true, "uninstall": true, "push": true, "yank": true, "owner": true, "signin": true, "signout": true, "migrate": true}

var gemReadVerbs = map[string]bool{"list": true, "search": true, "info": true, "which": true, "check": true, "environment": true, "sources": true, "help": true, "--version": true}

func checkGem(argv []string) (Risk, string, bool) {
	v := verb(argv, nil, "")
	switch {
	case v == "":
		return RiskMedium, ReasonPackageManager, false
	case gemWriteVerbs[v]:
		return RiskHigh, ReasonPackageManager, true
	case gemReadVerbs[v]:
		return RiskLow, "", true
	}
	return RiskMedium, ReasonPackageManager, false
}

var cargoWriteVerbs = map[string]bool{
	"install": true, "uninstall": true, "publish": true, "yank": true, "owner": true, "login": true, "build": true,
	"run": true, "test": true, "bench": true, "new": true, "init": true, "fetch": true, "add": true, "remove": true,
	"update": true, "upgrade": true, "rustc": true, "rustdoc": true, "package": true, "clean": true,
}

var cargoReadVerbs = map[string]bool{"search": true, "metadata": true, "version": true, "help": true, "doc": true}

func checkCargo(argv []string) (Risk, string, bool) {
	v := verb(argv, nil, "")
	switch {
	case v == "":
		return RiskMedium, ReasonPackageManager, false
	case cargoWriteVerbs[v]:
		return RiskHigh, ReasonPackageManager, true
	case cargoReadVerbs[v]:
		return RiskLow, "", true
	}
	return RiskMedium, ReasonPackageManager, false
}

var goWriteVerbs = map[string]bool{"build": true, "run": true, "install": true, "get": true, "test": true, "generate": true, "work": true, "mod": true, "vet": true}

var goReadVerbs = map[string]bool{"version": true, "env": true, "list": true, "doc": true, "fmt": true, "tool": true, "help": true, "bug": true, "telemetry": true}

func checkGo(argv []string) (Risk, string, bool) {
	v := verb(argv, map[string]bool{"C": true, "modfile": true, "p": true, "o": true, "tags": true, "trimpath": true, "race": true, "covermode": true, "buildvcs": true}, "Cpo")
	switch {
	case v == "":
		return RiskMedium, ReasonBuild, false
	case goWriteVerbs[v]:
		return RiskHigh, ReasonInterpreter, true
	case goReadVerbs[v]:
		return RiskLow, "", true
	}
	return RiskMedium, ReasonBuild, false
}

var zypperWriteVerbs = map[string]bool{
	"in": true, "install": true, "rm": true, "remove": true, "up": true, "update": true, "dup": true,
	"dist-upgrade": true, "ar": true, "addrepo": true, "mr": true, "modifyrepo": true, "rr": true,
	"removerepo": true, "ref": true, "refresh": true, "clean": true, "patch": true, "si": true,
	"source-install": true, "ve": true, "verify": true, "al": true, "addlock": true, "rl": true,
	"removelock": true, "lp": true, "list-patches": true,
}

var zypperReadVerbs = map[string]bool{
	"se": true, "search": true, "info": true, "lr": true, "list-repos": true, "ls": true,
	"list-schemas": true, "pa": true, "list-packages": true, "pt": true, "list-patches": true, "pd": true,
	"patches": true, "wp": true, "what-provides": true, "if": true, "packages": true, "products": true,
	"patterns": true,
}

func checkZypper(argv []string) (Risk, string, bool) {
	v := verb(argv, map[string]bool{"root": true, "installroot": true, "reposd-dir": true, "cache-dir": true}, "rn")
	switch {
	case v == "":
		return RiskMedium, ReasonPackageManager, false
	case zypperWriteVerbs[v]:
		return RiskHigh, ReasonPackageManager, true
	case zypperReadVerbs[v]:
		return RiskLow, "", true
	}
	return RiskMedium, ReasonPackageManager, false
}

func checkPacman(argv []string) (Risk, string, bool) {
	for _, a := range argv {
		if !strings.HasPrefix(a, "-") || strings.HasPrefix(a, "--") {
			continue
		}
		body := a[1:]
		switch {
		case strings.ContainsAny(body, "SRUF"):
			return RiskHigh, ReasonPackageManager, true
		case strings.ContainsAny(body, "QT"):
			return RiskLow, "", true
		}
	}
	for _, a := range argv {
		switch a {
		case "--sync", "--remove", "--upgrade", "--refresh", "--database":
			return RiskHigh, ReasonPackageManager, true
		case "--query", "--search":
			return RiskLow, "", true
		}
	}
	return RiskMedium, ReasonPackageManager, false
}

var apkWriteVerbs = map[string]bool{
	"add": true, "del": true, "fix": true, "update": true, "upgrade": true, "cache": true, "index": true,
	"fetch": true, "manifest": true, "mkpkg": true, "audit": true, "verify": true, "stats": true,
}

var apkReadVerbs = map[string]bool{"info": true, "search": true, "list": true, "version": true, "dot": true, "policy": true}

func checkApk(argv []string) (Risk, string, bool) {
	v := verb(argv, map[string]bool{"repository": true, "allowed-untrusted": false, "progress": false}, "Xp")
	switch {
	case v == "":
		return RiskMedium, ReasonPackageManager, false
	case apkWriteVerbs[v]:
		if v == "cache" && verbAfter(argv, "cache") == "clean" {
			return RiskHigh, ReasonPackageManager, true
		}
		if v == "cache" {
			return RiskHigh, ReasonPackageManager, true
		}
		if v == "version" || v == "stats" || v == "audit" {
			return RiskLow, "", true
		}
		return RiskHigh, ReasonPackageManager, true
	case apkReadVerbs[v]:
		return RiskLow, "", true
	}
	return RiskMedium, ReasonPackageManager, false
}

var brewWriteVerbs = map[string]bool{
	"install": true, "uninstall": true, "upgrade": true, "update": true, "cleanup": true, "tap": true,
	"untap": true, "services": true, "link": true, "unlink": true, "pin": true, "unpin": true,
	"postinstall": true, "reinstall": true, "deps": true, "bottle": true,
}

var brewReadVerbs = map[string]bool{
	"search": true, "info": true, "list": true, "outdated": true, "doctor": true, "config": true,
	"leaves": true, "uses": true, "desc": true, "home": true, "missing": true, "--version": true,
}

func checkBrew(argv []string) (Risk, string, bool) {
	v := verb(argv, nil, "")
	switch {
	case v == "":
		return RiskMedium, ReasonPackageManager, false
	case brewWriteVerbs[v]:
		return RiskHigh, ReasonPackageManager, true
	case brewReadVerbs[v]:
		return RiskLow, "", true
	}
	return RiskMedium, ReasonPackageManager, false
}

var snapWriteVerbs = map[string]bool{
	"install": true, "remove": true, "refresh": true, "revert": true, "disable": true, "enable": true,
	"switch": true, "connect": true, "disconnect": true, "set": true, "unset": true, "restart": true,
	"stop": true, "start": true, "try": true, "run": true, "ack": true, "create-key": true,
	"sign-known": true, "export": true, "acknowledged": true, "download": true, "save": true, "restore": true,
}

var snapReadVerbs = map[string]bool{"list": true, "find": true, "info": true, "changes": true, "version": true, "names": true, "run": true, "help": true}

func checkSnap(argv []string) (Risk, string, bool) {
	v := verb(argv, nil, "")
	switch {
	case v == "":
		return RiskMedium, ReasonPackageManager, false
	case snapWriteVerbs[v]:
		return RiskHigh, ReasonPackageManager, true
	case snapReadVerbs[v]:
		return RiskLow, "", true
	}
	return RiskMedium, ReasonPackageManager, false
}

func checkRpm(argv []string) (Risk, string, bool) {
	for _, a := range argv {
		switch {
		case strings.HasPrefix(a, "--"):
			switch a {
			case "--install", "--erase", "--upgrade", "--freshen", "--rebuilddb", "--initdb", "--addsign", "--resign", "--import":
				return RiskHigh, ReasonPackageManager, true
			case "--query", "--verify", "--checksig", "--version":
				return RiskLow, "", true
			}
		case strings.HasPrefix(a, "-") && len(a) > 1:
			body := a[1:]
			if strings.ContainsAny(body, "iUF") {
				return RiskHigh, ReasonPackageManager, true
			}
			if strings.ContainsAny(body, "qKV") {
				return RiskLow, "", true
			}
		}
	}
	return RiskMedium, ReasonPackageManager, false
}
