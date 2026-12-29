package config_test

import (
	"strings"
	"testing"

	"mssh/internal/config"
)

const automationBase = `version: 1
hosts:
  - name: node
    address: 127.0.0.1
login_profiles:
  - name: app
    steps:
      - action: su
        user: appuser
groups:
  - name: web
`

func TestValidateAutomationBaseline(t *testing.T) {
	cfg, err := config.LoadBytes([]byte(automationBase+`
commands:
  - name: greet
    command: "echo {{who}}"
    targets: [node]
    groups: [web]
    params:
      - name: who
        type: string
        default: world
      - name: mode
        type: enum
        allowed: [fast, slow]
    confirm: true
  - name: login-app
    login_profile: app
    targets: [node]
services:
  - name: web
    environments:
      local:
        kind: process
        process: nginx
      prod:
        kind: systemd
        host: node
        unit: nginx.service
      dev:
        kind: container
        host: node
        container_name: web
      staging:
        kind: kubernetes
        namespace: prod
        workload_kind: deployment
        workload_name: web
workflows:
  - name: rollout
    params:
      - name: who
        type: string
    steps:
      - id: first
        action:
          kind: exec
          host: node
          command: "echo step-{{who}}"
      - id: wait
        when: "steps.first.status == \"succeeded\""
        wait: 1s
        retries: 2
        retry_delay: 500ms
        on_failure: rollback
        action:
          kind: service
          service: web
          environment: prod
          operation: restart
`), "test")
	if err != nil {
		t.Fatalf("valid automation config rejected: %v", err)
	}
	if len(cfg.Commands) != 2 || len(cfg.Services) != 1 || len(cfg.Workflows) != 1 {
		t.Fatalf("unexpected parsed config: %+v", cfg)
	}
	if cfg.Commands[0].Params[1].Type != config.ParamEnum || len(cfg.Workflows[0].Steps) != 2 {
		t.Fatalf("unexpected command/workflow parse: %+v", cfg)
	}
}

func TestValidateAutomationErrors(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{"duplicate command", `
commands:
  - name: greet
    command: echo one
  - name: greet
    command: echo two
`, "duplicate quick command"},
		{"command without body", `
commands:
  - name: greet
`, "requires a command or a login_profile"},
		{"command with both bodies", `
commands:
  - name: greet
    command: echo hi
    login_profile: app
`, "cannot declare both"},
		{"unknown target host", `
commands:
  - name: greet
    command: echo hi
    targets: [ghost]
`, `unknown host "ghost"`},
		{"unknown target group", `
commands:
  - name: greet
    command: echo hi
    groups: [missing]
`, `unknown group "missing"`},
		{"unknown login profile", `
commands:
  - name: greet
    login_profile: missing-login
`, `unknown login profile "missing-login"`},
		{"invalid command name", `
commands:
  - name: "bad name!"
    command: echo hi
`, "invalid command name"},
		{"unknown param type", `
commands:
  - name: greet
    command: echo hi
    params:
      - name: who
        type: bogus
`, `unknown parameter type "bogus"`},
		{"enum without allowed", `
commands:
  - name: greet
    command: echo hi
    params:
      - name: mode
        type: enum
`, "requires allowed values"},
		{"allowed on non-enum", `
commands:
  - name: greet
    command: echo hi
    params:
      - name: who
        type: string
        allowed: [a, b]
`, "only valid for enum"},
		{"duplicate param", `
commands:
  - name: greet
    command: echo hi
    params:
      - name: who
        type: string
      - name: who
        type: string
`, "duplicate parameter"},
		{"bad param pattern", `
commands:
  - name: greet
    command: echo hi
    params:
      - name: who
        type: string
        pattern: "[unterminated"
`, "invalid regular expression"},
		{"workflow param validation", `
workflows:
  - name: wf
    params:
      - name: mode
        type: enum
    steps:
      - id: a
        action:
          kind: exec
          command: echo hi
`, "requires allowed values"},
		{"duplicate service", `
services:
  - name: web
    environments:
      local: {kind: process, process: nginx}
  - name: web
    environments:
      local: {kind: process, process: nginx}
`, "duplicate service profile"},
		{"service without environments", `
services:
  - name: web
    environments: {}
`, "at least one environment"},
		{"unknown service kind", `
services:
  - name: web
    environments:
      local: {kind: nomad}
`, `unknown environment kind "nomad"`},
		{"systemd without unit", `
services:
  - name: web
    environments:
      prod: {kind: systemd, host: node}
`, "requires a unit"},
		{"process without pattern", `
services:
  - name: web
    environments:
      local: {kind: process}
`, "requires a pattern"},
		{"container without name", `
services:
  - name: web
    environments:
      dev: {kind: container}
`, "requires a container name"},
		{"kubernetes without workload", `
services:
  - name: web
    environments:
      staging: {kind: kubernetes, workload_kind: deployment}
`, "requires a workload or pod"},
		{"service unknown host", `
services:
  - name: web
    environments:
      prod: {kind: systemd, host: ghost, unit: nginx}
`, `unknown host "ghost"`},
		{"workflow without steps", `
workflows:
  - name: wf
`, "at least one step"},
		{"duplicate step id", `
workflows:
  - name: wf
    steps:
      - id: a
        action: {kind: exec, command: echo hi}
      - id: a
        action: {kind: exec, command: echo hi}
`, "duplicate step id"},
		{"step without action or wait", `
workflows:
  - name: wf
    steps:
      - id: a
`, "requires an action or a wait"},
		{"unknown action kind", `
workflows:
  - name: wf
    steps:
      - id: a
        action: {kind: teleport, command: echo hi}
`, `unknown action kind "teleport"`},
		{"exec without command", `
workflows:
  - name: wf
    steps:
      - id: a
        action: {kind: exec}
`, "requires a command"},
		{"service action unknown service", `
workflows:
  - name: wf
    steps:
      - id: a
        action: {kind: service, service: ghost, environment: prod, operation: restart}
`, `unknown service profile "ghost"`},
		{"service action without environment", `
services:
  - name: web
    environments:
      local: {kind: process, process: nginx}
workflows:
  - name: wf
    steps:
      - id: a
        action: {kind: service, service: web, operation: restart}
`, "requires an environment"},
		{"goto unknown target", `
workflows:
  - name: wf
    steps:
      - id: a
        on_failure: goto:missing
        action: {kind: exec, command: echo hi}
`, "not a step id"},
		{"invalid on_failure", `
workflows:
  - name: wf
    steps:
      - id: a
        on_failure: explode
        action: {kind: exec, command: echo hi}
`, "must be stop, continue, rollback or goto"},
		{"negative retries", `
workflows:
  - name: wf
    steps:
      - id: a
        retries: -1
        action: {kind: exec, command: echo hi}
`, "must not be negative"},
		{"negative timeout", `
workflows:
  - name: wf
    steps:
      - id: a
        action: {kind: exec, command: echo hi, timeout: -1s}
`, "must not be negative"},
		{"negative environment tail", `
services:
  - name: web
    environments:
      local: {kind: process, process: nginx, tail: -1}
`, "must not be negative"},
		{"invalid workflow name", `
workflows:
  - name: "bad name"
    steps:
      - id: a
        action: {kind: exec, command: echo hi}
`, "invalid workflow name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := config.LoadBytes([]byte(automationBase+tc.yaml), "test")
			if err == nil {
				t.Fatalf("expected validation error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
}
