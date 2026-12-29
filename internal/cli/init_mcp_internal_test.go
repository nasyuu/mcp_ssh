package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/mcpconfig"
	"mssh/internal/skills"
)

func TestRunInitNonInteractivePortableAndExisting(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	var out bytes.Buffer
	if err := runInit(strings.NewReader(""), &out, initOptions{nonInteractive: true, dataDir: dir}); err != nil {
		t.Fatalf("init: %v", err)
	}
	if !strings.Contains(out.String(), "created") || !strings.Contains(out.String(), "data directory: "+dir) {
		t.Fatalf("init output = %q", out.String())
	}
	for _, d := range initDirs {
		if st, err := os.Stat(filepath.Join(dir, d)); err != nil || !st.IsDir() {
			t.Fatalf("init dir %s: %v", d, err)
		}
	}
	cfg, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if err != nil || !strings.Contains(string(cfg), "version: 1") {
		t.Fatalf("config = %q, %v", cfg, err)
	}
	// Existing configuration is not overwritten.
	if err := runInit(strings.NewReader(""), &out, initOptions{nonInteractive: true, dataDir: dir}); !errors.Is(err, errcode.ErrConfigInvalid) {
		t.Fatalf("second init err = %v", err)
	}
	// Portable layout switches the credential store to file.
	portableDir := filepath.Join(t.TempDir(), "portable")
	out.Reset()
	if err := runInit(strings.NewReader(""), &out, initOptions{nonInteractive: true, dataDir: portableDir, portable: portableDir}); err != nil {
		t.Fatalf("portable init: %v", err)
	}
	if !strings.Contains(out.String(), "portable mode") {
		t.Fatalf("portable output = %q", out.String())
	}
	pc, err := os.ReadFile(filepath.Join(portableDir, "config.yaml"))
	if err != nil || !strings.Contains(string(pc), "backend: file") {
		t.Fatalf("portable config = %q, %v", pc, err)
	}
	if !strings.Contains(string(pc), "Portable layout") {
		t.Fatalf("portable header missing: %q", pc)
	}
	// Data path that is a regular file fails directory creation.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runInit(strings.NewReader(""), &out, initOptions{nonInteractive: true, dataDir: blocker}); !errors.Is(err, errcode.ErrConfigInvalid) {
		t.Fatalf("blocked init err = %v", err)
	}
	// Config write failure: config.yaml is a directory.
	badDir := filepath.Join(t.TempDir(), "bad")
	if err := os.MkdirAll(filepath.Join(badDir, "config.yaml"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := runInit(strings.NewReader(""), &out, initOptions{nonInteractive: true, dataDir: badDir}); !errors.Is(err, errcode.ErrConfigInvalid) {
		t.Fatalf("config write failure err = %v", err)
	}
}

func TestAskInitAndHelpers(t *testing.T) {
	var out bytes.Buffer
	a, err := askInit(strings.NewReader("\n\n"), &out)
	if err != nil || a.Language != "zh-CN" || a.Mode != config.ModeReadonly {
		t.Fatalf("askInit defaults = %+v, %v", a, err)
	}
	a, err = askInit(strings.NewReader("en-US\noperations\n"), &out)
	if err != nil || a.Language != "en-US" || a.Mode != config.ModeOperations {
		t.Fatalf("askInit custom = %+v, %v", a, err)
	}
	if _, err := askInit(strings.NewReader("en\nbogus\n"), &out); !errors.Is(err, errcode.ErrInvalidArgument) {
		t.Fatalf("askInit invalid mode err = %v", err)
	}
	if !strings.Contains(string(initHeader(initAnswers{portable: true})), "Portable layout") {
		t.Fatal("portable header comment missing")
	}
	if strings.Contains(string(initHeader(initAnswers{})), "Portable layout") {
		t.Fatal("unexpected portable header")
	}
	if isTerminal(strings.NewReader("")) {
		t.Fatal("string reader is not a terminal")
	}
	tmp := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(tmp, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if isTerminal(f) {
		t.Fatal("regular file is not a terminal")
	}
	_ = f.Close()
	// flagValue checks local, inherited, then missing flags.
	parent := &cobra.Command{Use: "root"}
	parent.PersistentFlags().String("data-dir", "/inherited", "")
	child := &cobra.Command{Use: "child"}
	child.Flags().String("local", "v", "")
	parent.AddCommand(child)
	if got := flagValue(child, "local"); got != "v" {
		t.Fatalf("flagValue local = %q", got)
	}
	if got := flagValue(child, "data-dir"); got != "/inherited" {
		t.Fatalf("flagValue inherited = %q", got)
	}
	if got := flagValue(child, "missing"); got != "" {
		t.Fatalf("flagValue missing = %q", got)
	}
	// newInitCmd wires flags and data-dir handling.
	dir := filepath.Join(t.TempDir(), "cmd-init")
	cmd := newInitCmd(strings.NewReader(""), &out)
	cmd.Flags().String("data-dir", "", "")
	if err := cmd.Flags().Set("data-dir", dir); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Flags().Set("non-interactive", "true"); err != nil {
		t.Fatal(err)
	}
	cmd.SetContext(context.Background())
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("newInitCmd RunE: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.yaml")); err != nil {
		t.Fatal(err)
	}
	// Portable flag wins over data-dir.
	dir2 := filepath.Join(t.TempDir(), "cmd-portable")
	cmd2 := newInitCmd(strings.NewReader(""), &out)
	if err := cmd2.Flags().Set("portable", dir2); err != nil {
		t.Fatal(err)
	}
	cmd2.SetContext(context.Background())
	if err := cmd2.RunE(cmd2, nil); err != nil {
		t.Fatalf("portable RunE: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir2, "config.yaml")); err != nil {
		t.Fatal(err)
	}
}

func TestMCPConfigSkillsAndServeErrors(t *testing.T) {
	var out bytes.Buffer
	g := &globalFlags{output: "text"}
	cmd := newMCPConfigCmd(g, &out)
	cmd.SetContext(context.Background())
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("mcp config default: %v", err)
	}
	if !strings.Contains(out.String(), "mssh") || !strings.Contains(out.String(), "mcp") {
		t.Fatalf("default config = %q", out.String())
	}
	out.Reset()
	for _, kv := range [][2]string{{"client", mcpconfig.ClientGeneric}, {"command", "/opt/mssh"}, {"preset", "readonly"}} {
		if err := cmd.Flags().Set(kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
	}
	g.dataDir = "/data/dir"
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("mcp config custom: %v", err)
	}
	if !strings.Contains(out.String(), "/opt/mssh") || !strings.Contains(out.String(), "/data/dir") || !strings.Contains(out.String(), "readonly") || strings.Contains(out.String(), "--verbose") {
		t.Fatalf("custom config = %q", out.String())
	}
	out.Reset()
	if err := cmd.Flags().Set("arg", "--verbose"); err != nil {
		t.Fatal(err)
	}
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("mcp config override args: %v", err)
	}
	if !strings.Contains(out.String(), "--verbose") || strings.Contains(out.String(), "/data/dir") {
		t.Fatalf("override args config = %q", out.String())
	}
	out.Reset()
	if err := cmd.Flags().Set("client", "does-not-exist"); err != nil {
		t.Fatal(err)
	}
	if err := cmd.RunE(cmd, nil); err == nil {
		t.Fatal("invalid mcp client must fail")
	}
	bad := newMCPConfigCmd(&globalFlags{}, failingWriter{err: errors.New("write")})
	if err := bad.RunE(bad, nil); !errors.Is(err, errors.New("write")) && (err == nil || !strings.Contains(err.Error(), "write")) {
		t.Fatalf("mcp config writer err = %v", err)
	}

	// mcp parent command registers all three subcommands.
	parent := newMCPCmd(g, &out)
	names := map[string]bool{}
	for _, c := range parent.Commands() {
		names[c.Name()] = true
	}
	for _, n := range []string{"serve", "config", "skills"} {
		if !names[n] {
			t.Fatalf("mcp subcommand %s missing", n)
		}
	}
	// skills list/show/install.
	skillsCmd := newMCPSkillsCmd(&globalFlags{dataDir: t.TempDir()}, &out)
	byName := map[string]*cobra.Command{}
	for _, c := range skillsCmd.Commands() {
		byName[c.Name()] = c
	}
	out.Reset()
	if err := byName["list"].RunE(byName["list"], nil); err != nil {
		t.Fatalf("skills list: %v", err)
	}
	namesList := skills.Names()
	if len(namesList) == 0 || !strings.Contains(out.String(), namesList[0]) {
		t.Fatalf("skills list output = %q", out.String())
	}
	out.Reset()
	if err := byName["show"].RunE(byName["show"], []string{namesList[0]}); err != nil {
		t.Fatalf("skills show: %v", err)
	}
	if !strings.Contains(out.String(), "MSSH") {
		t.Fatalf("skills show output = %q", out.String())
	}
	if err := byName["show"].RunE(byName["show"], []string{"missing-skill"}); err == nil {
		t.Fatal("unknown skill must fail")
	}
	installDir := filepath.Join(t.TempDir(), "skills-out")
	if err := byName["install"].Flags().Set("dir", installDir); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := byName["install"].RunE(byName["install"], nil); err != nil {
		t.Fatalf("skills install: %v", err)
	}
	if !strings.Contains(out.String(), installDir) {
		t.Fatalf("skills install output = %q", out.String())
	}
	if _, err := os.Stat(filepath.Join(installDir, namesList[0], "SKILL.md")); err != nil {
		t.Fatalf("installed skill missing: %v", err)
	}
	// Default install location.
	defaultDir := t.TempDir()
	defCmd := newMCPSkillsCmd(&globalFlags{dataDir: defaultDir}, &out)
	for _, c := range defCmd.Commands() {
		if c.Name() == "install" {
			if err := c.RunE(c, nil); err != nil {
				t.Fatalf("default skills install: %v", err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(defaultDir, "skills", namesList[0], "SKILL.md")); err != nil {
		t.Fatalf("default skill missing: %v", err)
	}

	// mcp serve with a missing daemon returns an error instead of serving.
	serve := newMCPServeCmd(&globalFlags{dataDir: t.TempDir()})
	serve.SetContext(context.Background())
	if err := serve.RunE(serve, nil); err == nil {
		t.Fatal("mcp serve without daemon must fail")
	}
	// doctor: invalid output, missing daemon, and non-JSON rendering path.
	d := newDoctorCmd(&globalFlags{dataDir: t.TempDir(), output: "invalid"}, &out)
	d.SetContext(context.Background())
	if err := d.RunE(d, nil); !errors.Is(err, errcode.ErrInvalidArgument) {
		t.Fatalf("doctor invalid output err = %v", err)
	}
	d = newDoctorCmd(&globalFlags{dataDir: t.TempDir(), output: "text"}, &out)
	d.SetContext(context.Background())
	if err := d.RunE(d, nil); err == nil {
		t.Fatal("doctor without daemon must fail")
	}
}
