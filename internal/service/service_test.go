package service_test

import (
	"strings"
	"testing"

	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/service"
)

func testConfig() *config.Config {
	return &config.Config{Services: []config.ServiceProfile{
		{
			Name:        "web",
			Description: "Web tier",
			Environments: map[string]config.ServiceEnvironment{
				"prod":   {Kind: config.ServiceSystemd, Host: "web1", Unit: "nginx.service"},
				"worker": {Kind: config.ServiceProcess, Host: "web1", Process: "app-worker --loop"},
				"docker": {Kind: config.ServiceContainer, Host: "local", Runtime: "docker", ContainerName: "web-app"},
				"k8s":    {Kind: config.ServiceKubernetes, Kubeconfig: "/k", Context: "prod", Namespace: "shop", WorkloadKind: "deployment", WorkloadName: "web", Tail: 20},
				"pod":    {Kind: config.ServiceKubernetes, Namespace: "shop", Pod: "web-0"},
			},
		},
		{
			Name: "broken",
			Environments: map[string]config.ServiceEnvironment{
				"no-container": {Kind: config.ServiceContainer},
				"no-unit":      {Kind: config.ServiceSystemd},
				"no-kube":      {Kind: config.ServiceKubernetes},
				"weird":        {Kind: "telnet"},
			},
		},
	}}
}

func TestListIsSortedAndDescribesBindings(t *testing.T) {
	list := service.List(testConfig())
	if len(list) != 2 || list[0].Name != "web" || list[1].Name != "broken" {
		t.Fatalf("list = %+v", list)
	}
	if len(list[0].Environments) != 5 {
		t.Fatalf("environments = %+v", list[0].Environments)
	}
	envs := list[0].Environments
	if envs[0].Name != "docker" || envs[1].Name != "k8s" || envs[2].Name != "pod" || envs[3].Name != "prod" || envs[4].Name != "worker" {
		t.Fatalf("order = %+v", envs)
	}
	if envs[0].Container != "web-app" || envs[1].Workload != "deployment/web" || envs[3].Unit != "nginx.service" {
		t.Fatalf("descriptions = %+v", envs)
	}
	if len(service.List(nil)) != 0 {
		t.Fatal("nil config should list nothing")
	}
	if got := service.Operations(); len(got) != 5 || got[0] != "status" || got[4] != "logs" {
		t.Fatalf("operations = %v", got)
	}
}

func TestResolveSystemdAndProcess(t *testing.T) {
	cfg := testConfig()
	cases := []struct {
		req  service.Request
		want string
		read bool
	}{
		{service.Request{Service: "web", Environment: "prod", Operation: "status"}, "systemctl status --no-pager -- 'nginx.service'", true},
		{service.Request{Service: "web", Environment: "prod", Operation: "restart"}, "systemctl restart -- 'nginx.service'", false},
		{service.Request{Service: "web", Environment: "prod", Operation: "logs"}, "journalctl -u 'nginx.service' -n 100 --no-pager", true},
		{service.Request{Service: "web", Environment: "prod", Operation: "logs", Tail: 7}, "journalctl -u 'nginx.service' -n 7 --no-pager", true},
		{service.Request{Service: "web", Environment: "worker", Operation: "status"}, "pgrep -af -- 'app-worker --loop'", true},
		{service.Request{Service: "web", Environment: "worker", Operation: "start"}, "nohup sh -c 'app-worker --loop' >/dev/null 2>&1 &", false},
		{service.Request{Service: "web", Environment: "worker", Operation: "stop"}, "pkill -f -- 'app-worker --loop'", false},
		{service.Request{Service: "web", Environment: "worker", Operation: "restart"}, "pkill -f -- 'app-worker --loop' || true; nohup sh -c 'app-worker --loop' >/dev/null 2>&1 &", false},
	}
	for _, tc := range cases {
		plan, err := service.Resolve(cfg, tc.req)
		if err != nil {
			t.Fatalf("resolve %+v: %v", tc.req, err)
		}
		if plan.Command != tc.want {
			t.Fatalf("resolve %+v command = %q, want %q", tc.req, plan.Command, tc.want)
		}
		if plan.Read() != tc.read {
			t.Fatalf("resolve %+v read = %v", tc.req, plan.Read())
		}
		if plan.Host != "web1" {
			t.Fatalf("host = %q", plan.Host)
		}
	}
	// Process logs are not available.
	_, err := service.Resolve(cfg, service.Request{Service: "web", Environment: "worker", Operation: "logs"})
	if errcode.Code(err) != errcode.CodeCapabilityUnavailable {
		t.Fatalf("process logs error = %v", err)
	}
}

func TestResolveContainerAndKubernetes(t *testing.T) {
	cfg := testConfig()
	plan, err := service.Resolve(cfg, service.Request{Service: "web", Environment: "docker", Operation: "restart"})
	if err != nil || plan.Kind != config.ServiceContainer || plan.Runtime != "docker" || plan.Container != "web-app" {
		t.Fatalf("container plan = %+v err=%v", plan, err)
	}
	plan, err = service.Resolve(cfg, service.Request{Service: "web", Environment: "docker", Operation: "logs", Tail: 15})
	if err != nil || plan.Detail["tail"] != "15" {
		t.Fatalf("container logs plan = %+v err=%v", plan, err)
	}

	status, err := service.Resolve(cfg, service.Request{Service: "web", Environment: "k8s", Operation: "status"})
	if err != nil || status.Cluster == nil || status.Cluster.Action != "rollout.status" || status.Cluster.Context != "prod" || status.Cluster.WorkloadName != "web" || status.Cluster.Tail != 20 {
		t.Fatalf("k8s status plan = %+v err=%v", status, err)
	}
	logs, err := service.Resolve(cfg, service.Request{Service: "web", Environment: "k8s", Operation: "logs"})
	if err != nil || logs.Cluster.Action != "logs" || logs.Cluster.Tail != 20 {
		t.Fatalf("k8s logs plan = %+v err=%v", logs, err)
	}
	restart, err := service.Resolve(cfg, service.Request{Service: "web", Environment: "k8s", Operation: "restart"})
	if err != nil || restart.Cluster.Action != "restart" {
		t.Fatalf("k8s restart plan = %+v err=%v", restart, err)
	}
	stop, err := service.Resolve(cfg, service.Request{Service: "web", Environment: "k8s", Operation: "stop"})
	if err != nil || stop.Cluster.Action != "scale" || stop.Cluster.Replicas != 0 {
		t.Fatalf("k8s stop plan = %+v err=%v", stop, err)
	}
	podStatus, err := service.Resolve(cfg, service.Request{Service: "web", Environment: "pod", Operation: "status"})
	if err != nil || podStatus.Cluster.Action != "get" || podStatus.Cluster.Kind != "pod" || podStatus.Cluster.Name != "web-0" {
		t.Fatalf("pod status plan = %+v err=%v", podStatus, err)
	}
	podRestart, err := service.Resolve(cfg, service.Request{Service: "web", Environment: "pod", Operation: "restart"})
	if err == nil || !strings.Contains(err.Error(), "workload_kind") {
		t.Fatalf("pod restart err = %v, plan=%+v", err, podRestart)
	}
}

func TestResolveErrors(t *testing.T) {
	cfg := testConfig()
	cases := []struct {
		req  service.Request
		code string
		msg  string
	}{
		{service.Request{Service: "web", Environment: "prod", Operation: "burn"}, errcode.CodeInvalidArgument, "unsupported"},
		{service.Request{Service: "ghost", Environment: "prod", Operation: "status"}, errcode.CodeNotFound, "not found"},
		{service.Request{Service: "web", Environment: "ghost", Operation: "status"}, errcode.CodeNotFound, "environment"},
		{service.Request{Service: "broken", Environment: "no-container", Operation: "status"}, errcode.CodeInvalidArgument, "no container"},
		{service.Request{Service: "broken", Environment: "no-unit", Operation: "status"}, errcode.CodeInvalidArgument, "no unit"},
		{service.Request{Service: "broken", Environment: "no-kube", Operation: "status"}, errcode.CodeInvalidArgument, "workload or pod"},
		{service.Request{Service: "broken", Environment: "no-kube", Operation: "restart"}, errcode.CodeInvalidArgument, "workload_kind"},
		{service.Request{Service: "broken", Environment: "weird", Operation: "status"}, errcode.CodeInvalidArgument, "unknown service environment kind"},
	}
	for _, tc := range cases {
		_, err := service.Resolve(cfg, tc.req)
		if errcode.Code(err) != tc.code || err == nil || !strings.Contains(err.Error(), tc.msg) {
			t.Fatalf("resolve %+v = %v, want %s containing %q", tc.req, err, tc.code, tc.msg)
		}
	}
	if _, err := service.Resolve(nil, service.Request{Service: "web"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("nil config error = %v", err)
	}
}
