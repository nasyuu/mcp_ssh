package termx_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/lease"
	"mssh/internal/redact"
	"mssh/internal/sshtest"
	"mssh/internal/sshx"
	"mssh/internal/termx"
)

// pocRecord prints one evidence line in a stable format that
// scripts/poc-report.sh collects into docs/reports/poc/phase-01.md.
func pocRecord(t *testing.T, poc, item, status, detail string) {
	t.Helper()
	t.Logf("POC\t%s\t%s\t%s\t%s", poc, item, status, detail)
}

// POC-01: two persistent shells side by side. Each keeps its own cwd and
// window size; closing one leaves the other fully usable (Q20-Q22).
func TestPOC01_PersistentShells(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-secret"}}})
	ctx := context.Background()
	a, _ := openShell(t, env, srv, "ops", "ops-secret", 24, 80)
	defer func() { _ = a.Close() }()
	b, _ := openShell(t, env, srv, "ops", "ops-secret", 30, 120)
	defer func() { _ = b.Close() }()

	dirA, dirB := t.TempDir(), t.TempDir()
	res, err := a.Run(ctx, "cd "+dirA, termx.RunOptions{Timeout: 5 * time.Second})
	if err != nil || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("a cd: %+v %v", res, err)
	}
	if _, err := b.Run(ctx, "cd "+dirB, termx.RunOptions{Timeout: 5 * time.Second}); err != nil {
		t.Fatal(err)
	}
	if err := a.Resize(40, 200); err != nil {
		t.Fatal(err)
	}
	pwdA, _ := a.Run(ctx, "pwd; stty size", termx.RunOptions{Timeout: 5 * time.Second})
	pwdB, _ := b.Run(ctx, "pwd; stty size", termx.RunOptions{Timeout: 5 * time.Second})
	if strings.TrimSpace(pwdA.Output) != dirA+"\n40 200" {
		t.Fatalf("shell A state = %q", pwdA.Output)
	}
	if strings.TrimSpace(pwdB.Output) != dirB+"\n30 120" {
		t.Fatalf("shell B state = %q", pwdB.Output)
	}
	pocRecord(t, "01", "two shells keep independent cwd and window size", "PASS",
		fmt.Sprintf("A=%q B=%q", strings.TrimSpace(pwdA.Output), strings.TrimSpace(pwdB.Output)))

	// Closing A must not affect B.
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-a.Done():
	default:
		t.Fatal("shell A still running after Close")
	}
	res, err = b.Run(ctx, "echo still-alive", termx.RunOptions{Timeout: 5 * time.Second})
	if err != nil || strings.TrimSpace(res.Output) != "still-alive" {
		t.Fatalf("shell B after closing A: %+v %v", res, err)
	}
	pocRecord(t, "01", "closing one shell leaves the other usable", "PASS", "B output: "+strings.TrimSpace(res.Output))
}

// POC-02: completion detection truth table. Every row states what the engine
// must report; "unknown" is the required answer when no receipt exists.
func TestPOC02_CompletionTruthTable(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-secret"}}})
	ctx := context.Background()
	sh, conn := openShell(t, env, srv, "ops", "ops-secret", 24, 80)
	defer func() { _ = sh.Close() }()

	// A lookalike marker with a different status: only the real marker may
	// decide the exit code (0), so a false match would surface as 9.
	nonceLookalike := "printf '\\036%s:9\\036\\n' deadbeefdeadbeefdeadbeefdeadbeef"
	cases := []struct {
		item       string
		cmd        string
		timeout    time.Duration
		wantCode   *int
		wantOut    string
		wantTimed  bool
		wantUnk    bool
		wantRec    bool
		wantOutHas string
	}{
		{"exit 0", "echo ok", 5 * time.Second, intp(0), "ok", false, false, false, ""},
		{"non-zero exit in subshell", "echo fail; (exit 7); echo status=$?", 5 * time.Second, intp(0), "fail\nstatus=7", false, false, false, ""},
		{"multi-line + heredoc", "cat <<'EOF'\nline1\nline2\nEOF", 5 * time.Second, intp(0), "line1\nline2", false, false, false, ""},
		{"stderr and pipeline status", "echo out; echo err >&2; false | true; echo pipe=$?", 5 * time.Second, intp(0), "out\nerr\npipe=0", false, false, false, ""},
		{"prompt-like marker text", "echo '[ops@node-a]$ echo hi'; " + nonceLookalike, 5 * time.Second, intp(0), "", false, false, false, "[ops@node-a]$ echo hi"},
		{"long silent command", "sleep 30", 700 * time.Millisecond, intp(130), "", true, false, false, ""},
		{"command reading stdin", "cat", 700 * time.Millisecond, intp(130), "", true, false, false, ""},
		// A command that reads stdin consumes the idle probe as its input; the
		// probe therefore never produces a marker and completion cannot be
		// established. The required answer is "unknown", never a guessed code.
		{"command consumes the recovery probe", "read x; echo got=$x", 700 * time.Millisecond, nil, "", true, true, false, ""},
	}
	for _, c := range cases {
		res, err := sh.Run(ctx, c.cmd, termx.RunOptions{Timeout: c.timeout, InterruptGrace: 1500 * time.Millisecond})
		status := "PASS"
		var problems []string
		if c.wantOutHas != "" {
			c.wantOut = c.wantOutHas
		}
		if !codeEqual(res.ExitCode, c.wantCode) {
			problems = append(problems, fmt.Sprintf("exit=%v want=%v", res.ExitCode, c.wantCode))
		}
		outOK := strings.TrimSpace(res.Output) == c.wantOut
		if c.wantOutHas != "" {
			outOK = strings.Contains(res.Output, c.wantOutHas)
		}
		if !outOK {
			problems = append(problems, fmt.Sprintf("output=%q want=%q", res.Output, c.wantOut))
		}
		if res.Recovered != c.wantRec {
			problems = append(problems, fmt.Sprintf("recovered=%v want=%v", res.Recovered, c.wantRec))
		}
		if res.TimedOut != c.wantTimed {
			problems = append(problems, fmt.Sprintf("timedout=%v want=%v", res.TimedOut, c.wantTimed))
		}
		if res.Unknown != c.wantUnk {
			problems = append(problems, fmt.Sprintf("unknown=%v want=%v", res.Unknown, c.wantUnk))
		}
		if c.wantUnk && !errors.Is(err, termx.ErrNoCompletion) {
			problems = append(problems, fmt.Sprintf("err=%v want ErrNoCompletion", err))
		}
		if !c.wantUnk && err != nil {
			problems = append(problems, fmt.Sprintf("err=%v", err))
		}
		if len(problems) > 0 {
			status = "FAIL"
		}
		pocRecord(t, "02", c.item, status, fmt.Sprintf("exit=%s timedout=%v unknown=%v output=%q %v", codeString(res.ExitCode), res.TimedOut, res.Unknown, strings.TrimSpace(res.Output), strings.Join(problems, "; ")))
	}

	// A login-shell exit ends the session with that status (reported, not
	// guessed) and the shell reports it is gone.
	exitShell, _ := openShell(t, env, srv, "ops", "ops-secret", 24, 80)
	res, err := exitShell.Run(ctx, "echo bye; exit 7", termx.RunOptions{Timeout: 5 * time.Second})
	// bash redraws the executing line ("exit") on its way out; the command's
	// own output precedes it.
	if err != nil || !res.ShellExited || codeString(res.ExitCode) != "7" || !strings.HasPrefix(strings.TrimSpace(res.Output), "bye") {
		t.Fatalf("shell exit: %+v %v", res, err)
	}
	pocRecord(t, "02", "login shell exit", "PASS", fmt.Sprintf("exit=%s shell_exited=%v output=%q", codeString(res.ExitCode), res.ShellExited, strings.TrimSpace(res.Output)))

	// Receipt lost: the connection drops before the marker arrives → unknown,
	// never a guessed success (Q44).
	drop, _ := openShell(t, env, srv, "ops", "ops-secret", 24, 80)
	go func() { time.Sleep(300 * time.Millisecond); srv.DropConnections() }()
	res, err = drop.Run(ctx, "echo before-drop; sleep 5; echo after-drop", termx.RunOptions{Timeout: 10 * time.Second})
	if !res.Unknown || res.ExitCode != nil || !errors.Is(err, termx.ErrClosed) {
		t.Fatalf("drop: %+v %v", res, err)
	}
	pocRecord(t, "02", "receipt lost (connection dropped mid-command)", "PASS", fmt.Sprintf("unknown=%v exit=%s err=%v", res.Unknown, codeString(res.ExitCode), err))
	_ = conn // keep the connection alive for the duration of the test
}

func intp(i int) *int { return &i }

func codeString(c *int) string {
	if c == nil {
		return "nil"
	}
	return fmt.Sprint(*c)
}

func codeEqual(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// POC-03: multi-level login through both paths, layer-by-layer exit, an
// inserted human authentication, and the identity gate.
func TestPOC03_MultiLevelLogin(t *testing.T) {
	env := sshtest.NewEnv(t)
	srvA := env.Start(t, sshtest.Options{Hostname: "node-a", Users: []sshtest.User{{Name: "ops", Password: "ops-secret"}},
		Su: map[string]sshtest.SuProfile{"appuser": {Password: "app-secret-a", Home: filepath.Join(env.Root(), "home", "appuser-a"), Prompt: "[appuser@node-a]$ "}}})
	srvB := env.Start(t, sshtest.Options{Hostname: "node-b", Users: []sshtest.User{{Name: "ops", Password: "ops-secret"}},
		Su: map[string]sshtest.SuProfile{"appuser": {Password: "app-secret", MFA: "424242", Home: filepath.Join(env.Root(), "home", "appuser"), Prompt: "[appuser@node-b]$ "}}})
	ctx := context.Background()

	// Path A: tunnel (direct-tcpip through node-a) then su on node-b.
	connB, err := sshx.Dial(ctx, sshx.Options{
		Target:         sshx.Target{Host: "127.0.0.1", Port: srvB.Port(), User: "ops", Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "secret://ops-b"}}},
		Jumps:          []sshx.Target{{Host: "127.0.0.1", Port: srvA.Port(), User: "ops", Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "secret://ops-a"}}}},
		Secrets:        sshx.MapSecrets{"secret://ops-a": "ops-secret", "secret://ops-b": "ops-secret"},
		KnownHostsFile: env.KnownHostsFile(), Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("tunnel dial: %v", err)
	}
	defer func() { _ = connB.Close() }()
	shB, err := termx.Open(ctx, termx.Options{Conn: connB})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = shB.Close() }()
	if id, err := shB.Run(ctx, "whoami; hostname", termx.RunOptions{Timeout: 5 * time.Second}); err != nil || strings.TrimSpace(id.Output) != "ops\nnode-b" {
		t.Fatalf("identity via tunnel: %+v %v", id, err)
	}
	pocRecord(t, "03", "tunnel path: jump → node-b identity verified", "PASS", strings.TrimSpace(mustRun(t, shB, "whoami; hostname")))

	// su with password + MFA (human authentication inserted).
	if err := shB.Send([]byte("su appuser\n")); err != nil {
		t.Fatal(err)
	}
	if err := shB.WaitFor(ctx, []byte("Password:"), 3*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := shB.Send([]byte("app-secret\n")); err != nil {
		t.Fatal(err)
	}
	if err := shB.WaitFor(ctx, []byte("Verification code:"), 3*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := shB.Send([]byte("424242\n")); err != nil {
		t.Fatal(err)
	}
	if err := shB.WaitFor(ctx, []byte("[appuser@node-b]$"), 3*time.Second); err != nil {
		t.Fatal(err)
	}
	who, err := shB.Run(ctx, "whoami; pwd", termx.RunOptions{Timeout: 5 * time.Second})
	if err != nil || strings.TrimSpace(who.Output) != "appuser\n"+filepath.Join(env.Root(), "home", "appuser") {
		t.Fatalf("appuser identity: %+v %v", who, err)
	}
	recent := string(shB.Recent())
	if strings.Contains(recent, "app-secret") || strings.Contains(recent, "424242") {
		t.Fatalf("secrets leaked into terminal history: %q", recent)
	}
	pocRecord(t, "03", "su with password + verification code; secrets never echoed", "PASS", strings.TrimSpace(who.Output)+" (history redacted)")

	// Layer-by-layer exit with verification at each step.
	if res, err := shB.Run(ctx, "exit", termx.RunOptions{Timeout: 2 * time.Second}); err != nil || !res.Recovered {
		t.Fatalf("exit appuser: %+v %v", res, err)
	}
	if id, err := shB.Run(ctx, "whoami", termx.RunOptions{Timeout: 5 * time.Second}); err != nil || strings.TrimSpace(id.Output) != "ops" {
		t.Fatalf("identity after exiting appuser: %+v %v", id, err)
	}
	pocRecord(t, "03", "exit one layer and re-verify identity", "PASS", "whoami=ops")

	// Path B: interactive second hop from a shell on node-a using the real
	// ssh client through the fixture shim.
	connA, err := sshx.Dial(ctx, sshx.Options{Target: sshx.Target{Host: "127.0.0.1", Port: srvA.Port(), User: "ops", Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "secret://ops-a"}}},
		Secrets: sshx.MapSecrets{"secret://ops-a": "ops-secret"}, KnownHostsFile: env.KnownHostsFile(), Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connA.Close() }()
	shA, err := termx.Open(ctx, termx.Options{Conn: connA})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = shA.Close() }()
	if err := shA.Send([]byte(fmt.Sprintf("ssh -p %d ops@127.0.0.1\n", srvB.Port()))); err != nil {
		t.Fatal(err)
	}
	if err := shA.WaitFor(ctx, []byte("assword:"), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := shA.Send([]byte("ops-secret\n")); err != nil {
		t.Fatal(err)
	}
	if err := shA.WaitFor(ctx, []byte("[ops@node-b]$"), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if id, err := shA.Run(ctx, "whoami; hostname", termx.RunOptions{Timeout: 5 * time.Second}); err != nil || strings.TrimSpace(id.Output) != "ops\nnode-b" {
		t.Fatalf("identity via interactive hop: %+v %v", id, err)
	}
	pocRecord(t, "03", "interactive path: ssh second hop → node-b identity verified", "PASS", strings.TrimSpace(mustRun(t, shA, "whoami; hostname")))

	// Exit the inner layer and verify we are back on node-a.
	if res, err := shA.Run(ctx, "exit", termx.RunOptions{Timeout: 2 * time.Second}); err != nil || !res.Recovered {
		t.Fatalf("exit inner hop: %+v %v", res, err)
	}
	if id, err := shA.Run(ctx, "hostname", termx.RunOptions{Timeout: 5 * time.Second}); err != nil || strings.TrimSpace(id.Output) != "node-a" {
		t.Fatalf("identity after exiting hop: %+v %v", id, err)
	}
	pocRecord(t, "03", "return through the interactive hop to node-a", "PASS", "hostname=node-a")

	// Identity gate: while a su is pending (identity not established), the
	// engine must refuse to run commands. We model the gate with a probe:
	// the shell cannot answer the readiness marker → write refused.
	if err := shA.Send([]byte("su appuser\n")); err != nil {
		t.Fatal(err)
	}
	if err := shA.WaitFor(ctx, []byte("Password:"), 3*time.Second); err != nil {
		t.Fatalf("su prompt: %v", err)
	}
	gateCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	res, err := shA.Run(gateCtx, "echo must-not-run", termx.RunOptions{Timeout: 800 * time.Millisecond, InterruptGrace: 300 * time.Millisecond})
	detail := fmt.Sprintf("exit=%v unknown=%v output=%q err=%v", res.ExitCode, res.Unknown, strings.TrimSpace(res.Output), err)
	if strings.Contains(res.Output, "must-not-run") || !res.Unknown {
		t.Fatalf("write during pending auth was executed: %s", detail)
	}
	pocRecord(t, "03", "identity unknown (auth pending): command refused, reported unknown", "PASS", detail)
	// Leave the pending su.
	_ = shA.Send([]byte{0x03})
}

func mustRun(t *testing.T, sh *termx.Shell, cmd string) string {
	t.Helper()
	res, err := sh.Run(context.Background(), cmd, termx.RunOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("%s: %v", cmd, err)
	}
	return res.Output
}

// POC-04: takeover between two writers on one shared terminal, lease epochs,
// holder disconnect, ordered input, and a redacted hand-over summary.
func TestPOC04_Takeover(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-secret"}}})
	ctx := context.Background()
	// The daemon-side shell shared by all clients.
	sh, _ := openShell(t, env, srv, "ops", "ops-secret", 24, 80)
	defer func() { _ = sh.Close() }()
	m := lease.NewManager(2 * time.Second)

	// Both clients grab at the same moment.
	var wg sync.WaitGroup
	var leases [2]*lease.Lease
	var errs [2]error
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			leases[i], errs[i] = m.Acquire("sess-1", fmt.Sprintf("client-%c", 'A'+i), 0)
		}(i)
	}
	wg.Wait()
	winner, loser := -1, -1
	for i := 0; i < 2; i++ {
		if errs[i] == nil {
			winner = i
		} else if !errors.Is(errs[i], lease.ErrTaken) {
			t.Fatalf("client %d: %v", i, errs[i])
		} else {
			loser = i
		}
	}
	if winner < 0 || loser < 0 {
		t.Fatalf("no single winner: %v %v", errs[0], errs[1])
	}
	pocRecord(t, "04", "simultaneous grab: exactly one writer", "PASS", fmt.Sprintf("winner=client-%c loser=client-%c epoch=%d", 'A'+winner, 'A'+loser, leases[winner].Epoch))

	// Only the holder's input reaches the terminal: a command issued through
	// the lease by the loser is refused before a byte is written, and the
	// holder's commands execute in order.
	w := leases[winner]
	loserID := fmt.Sprintf("client-%c", 'A'+loser)
	run := func(holder string, epoch uint64, cmd string) (termx.RunResult, error) {
		var res termx.RunResult
		err := m.WithWrite("sess-1", holder, epoch, func() error {
			var err error
			res, err = sh.Run(ctx, cmd, termx.RunOptions{Timeout: 5 * time.Second})
			return err
		})
		return res, err
	}
	if _, err := run(loserID, w.Epoch, "echo from-loser"); !errors.Is(err, lease.ErrTaken) {
		t.Fatalf("loser write: %v", err)
	}
	out, err := run(w.Holder, w.Epoch, "echo ordered-1; echo ordered-2")
	if err != nil || strings.TrimSpace(out.Output) != "ordered-1\nordered-2" {
		t.Fatalf("ordered input: %+v %v", out, err)
	}
	if strings.Contains(string(sh.Recent()), "from-loser") {
		t.Fatalf("loser's command reached the terminal: %q", sh.Recent())
	}
	pocRecord(t, "04", "loser's input never reaches the terminal; holder's input is ordered", "PASS", fmt.Sprintf("holder=%s epoch=%d output=%q", w.Holder, w.Epoch, strings.TrimSpace(out.Output)))

	// Holder disconnects without releasing: after the TTL the other client
	// acquires a new epoch and the old holder's writes are refused forever.
	time.Sleep(2200 * time.Millisecond)
	if err := m.Validate("sess-1", w.Holder, w.Epoch); !errors.Is(err, lease.ErrExpired) {
		t.Fatalf("holder after silence: %v", err)
	}
	nl, err := m.Acquire("sess-1", fmt.Sprintf("client-%c", 'A'+loser), 0)
	if err != nil || nl.Epoch != w.Epoch+1 || nl.Mode != lease.ModeReclaimed {
		t.Fatalf("takeover after disconnect: %+v %v", nl, err)
	}
	if _, err := run(w.Holder, w.Epoch, "echo late"); !errors.Is(err, lease.ErrTaken) {
		t.Fatalf("stale write after takeover: %v", err)
	}
	pocRecord(t, "04", "holder disconnect → lease expires → other client takes over with new epoch", "PASS", fmt.Sprintf("old epoch=%d new epoch=%d mode=%s", w.Epoch, nl.Epoch, nl.Mode))

	// Human forced takeover while a command is running: the command keeps
	// running (Q31), the agent's lease becomes stale, and the hand-over
	// summary handed to the human is redacted.
	if err := sh.Send([]byte("printf 'token=sk-live-1234567890abcdef\\n'; sleep 1; echo done\n")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	hl, err := m.ForceTakeover("sess-1", "human-1", "agent stuck on token rotation")
	if err != nil || hl.Mode != lease.ModeTakeover || hl.Epoch != nl.Epoch+1 {
		t.Fatalf("forced takeover: %+v %v", hl, err)
	}
	if err := m.Validate("sess-1", nl.Holder, nl.Epoch); !errors.Is(err, lease.ErrTaken) {
		t.Fatalf("agent after forced takeover: %v", err)
	}
	if err := sh.WaitFor(ctx, []byte("done"), 5*time.Second); err != nil {
		t.Fatalf("running command did not finish: %v", err)
	}
	r := redact.New()
	summary := r.Text(string(sh.Recent()))
	if strings.Contains(summary, "sk-live-1234567890abcdef") {
		t.Fatalf("hand-over summary leaks a secret: %q", summary)
	}
	if !strings.Contains(summary, "token=") {
		t.Fatalf("summary lost context: %q", summary)
	}
	pocRecord(t, "04", "human forced takeover keeps the running command; summary redacted", "PASS", fmt.Sprintf("secret replaced=%v lines=%d", !strings.Contains(summary, "sk-live"), strings.Count(summary, "\n")))
}
