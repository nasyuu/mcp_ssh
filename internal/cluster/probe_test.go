package cluster

import (
	"context"
	"strings"
	"testing"
)

func TestProbeDetectsDistribution(t *testing.T) {
	cases := []struct {
		name   string
		server string
		apis   string
		want   string
	}{
		{"vanilla", "v1.31.1", `{"groups":[{"name":"apps"}]}`, "kubernetes"},
		{"k3s", "v1.31.1+k3s1", "", "k3s"},
		{"rke2", "v1.31.1+rke2r1", "", "rke2"},
		{"openshift", "v1.31.1", `{"groups":[{"name":"apps.openshift.io"},{"name":"route.openshift.io"}]}`, "openshift"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeExec{fn: func(argv []string, _ []byte) ([]byte, []byte, int, error) {
				joined := strings.Join(argv, " ")
				switch {
				case strings.Contains(joined, "version -o json"):
					return []byte(`{"clientVersion":{"gitVersion":"v1.31.1"},"serverVersion":{"gitVersion":"` + tc.server + `"}}`), nil, 0, nil
				case strings.Contains(joined, "get --raw /apis"):
					return []byte(tc.apis), nil, 0, nil
				default:
					return nil, nil, 0, nil
				}
			}}
			p := NewClient(f.runner()).Probe(context.Background(), Target{Context: "prod"})
			if !p.Available || p.Server != tc.server {
				t.Fatalf("probe = %+v", p)
			}
			if p.Distribution != tc.want {
				t.Fatalf("distribution = %q, want %q", p.Distribution, tc.want)
			}
		})
	}
}

func TestProbeDistributionUnknownWhenUnavailable(t *testing.T) {
	f := fail(1, "not found")
	p := NewClient(f.runner()).Probe(context.Background(), Target{})
	if p.Available || p.Distribution != "" {
		t.Fatalf("probe = %+v", p)
	}
}
