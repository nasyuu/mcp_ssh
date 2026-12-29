package container

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestNetworksParseAndMissing(t *testing.T) {
	var got []string
	c := NewClient("docker", RunnerFunc(func(_ context.Context, argv []string, _ []byte) ([]byte, []byte, int, error) {
		got = append([]string(nil), argv...)
		body := strings.Join([]string{
			`{"ID":"n1","Name":"bridge","Driver":"bridge","Scope":"local","IPv6":"false","Internal":"false","Labels":"a=b"}`,
			`{"ID":"n2","Name":"appnet","Driver":"overlay","Scope":"swarm","IPv6":"true","Internal":true}`,
			`{"Name":"partial"}`,
		}, "\n")
		return []byte(body), nil, 0, nil
	}))
	nets, err := c.Networks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	wantArgv := []string{"docker", "network", "ls", "--format", "{{json .}}"}
	if !reflect.DeepEqual(got, wantArgv) {
		t.Fatalf("argv = %v, want %v", got, wantArgv)
	}
	if len(nets) != 3 {
		t.Fatalf("networks = %+v", nets)
	}
	if n := nets[0]; n.ID != "n1" || n.Name != "bridge" || n.Driver != "bridge" || n.Scope != "local" || n.IPv6 || n.Internal || n.Labels != "a=b" || len(n.Missing) != 0 {
		t.Fatalf("network row 0 = %+v", n)
	}
	if n := nets[1]; !n.IPv6 || !n.Internal || n.Labels != "" {
		t.Fatalf("network row 1 = %+v", n)
	}
	if n := nets[2]; !reflect.DeepEqual(n.Missing, []string{"id", "driver", "scope"}) {
		t.Fatalf("partial network missing = %v", n.Missing)
	}

	bad := NewClient("docker", RunnerFunc(func(context.Context, []string, []byte) ([]byte, []byte, int, error) {
		return []byte("{not-json"), nil, 0, nil
	}))
	if _, err := bad.Networks(context.Background()); err == nil {
		t.Fatal("malformed network row accepted")
	}
	failing := NewClient("docker", RunnerFunc(func(context.Context, []string, []byte) ([]byte, []byte, int, error) {
		return nil, []byte("daemon unavailable"), 1, nil
	}))
	if _, err := failing.Networks(context.Background()); err == nil {
		t.Fatal("network list failure ignored")
	}
}

func inspectJSON(id, name string, mounts []Mount) string {
	b, _ := json.Marshal([]map[string]any{{
		"Id": id, "Name": "/" + name,
		"Config": map[string]any{"Image": "alpine"},
		"State":  map[string]any{"Status": "running"},
		"Mounts": mounts,
	}})
	return string(b)
}

func TestMountLookupMatchesAndInspectsAll(t *testing.T) {
	var seen [][]string
	fake := RunnerFunc(func(_ context.Context, argv []string, _ []byte) ([]byte, []byte, int, error) {
		seen = append(seen, append([]string(nil), argv...))
		switch argv[1] {
		case "ps":
			if !containsArg(argv, "-a") {
				t.Fatalf("ps argv missing -a: %v", argv)
			}
			return []byte(`{"ID":"c1","Names":"web","State":"running"}` + "\n" + `{"ID":"c2","Names":"db","State":"exited"}` + "\n"), nil, 0, nil
		case "inspect":
			switch argv[2] {
			case "c1":
				return []byte(inspectJSON("c1", "web", []Mount{{Type: "volume", Name: "data", Source: "/var/lib/docker/volumes/data/_data", Destination: "/data", RW: true}})), nil, 0, nil
			case "c2":
				return []byte(inspectJSON("c2", "db", []Mount{{Type: "bind", Source: "/srv/data", Destination: "/var/lib/data", RW: false}})), nil, 0, nil
			}
		}
		return nil, []byte("unexpected"), 1, nil
	})
	c := NewClient("docker", fake)
	uses, err := c.MountLookup(context.Background(), "data", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(uses) != 1 || uses[0].ContainerID != "c1" || uses[0].Container != "web" || uses[0].Mount.Destination != "/data" {
		t.Fatalf("volume lookup = %+v", uses)
	}
	uses, err = c.MountLookup(context.Background(), "/srv/data/", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(uses) != 1 || uses[0].Container != "db" || uses[0].Mount.Source != "/srv/data" {
		t.Fatalf("path lookup = %+v", uses)
	}
	if len(seen) != 6 {
		t.Fatalf("expected 2 ps + 4 inspect calls across lookups, got %d: %v", len(seen), seen)
	}
	if _, err := c.MountLookup(context.Background(), "  ", true); err == nil {
		t.Fatal("empty mount source accepted")
	}
}

func containsArg(argv []string, want string) bool {
	for _, a := range argv {
		if a == want {
			return true
		}
	}
	return false
}
