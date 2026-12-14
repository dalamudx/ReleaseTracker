package runtimeprobe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPortainerCreateStatus(t *testing.T) {
	for _, tc := range []struct {
		want, got int
		ok        bool
	}{{201, 200, true}, {201, 201, true}, {201, 202, false}, {204, 200, false}, {204, 204, true}} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.got)
		}))
		p := Portainer{client: s.Client(), writeTimeout: time.Second}
		_, err := p.replicaWrite(t.Context(), http.MethodPost, s.URL, nil, tc.want)
		s.Close()
		if (err == nil) != tc.ok {
			t.Errorf("expected %d, received %d: %v", tc.want, tc.got, err)
		}
	}
}

func TestImageEnvKeepsOverridesAndValidatesAdditions(t *testing.T) {
	before := []any{"EXPLICIT=kept", "EMPTY="}
	body := recoveryObject{"Env": before}
	image := recoveryObject{"Env": []any{"EXPLICIT=new", "EMPTY=default", "ADDED=a=b"}}
	if err := applyImageDefaults(body, image); err != nil || !reflect.DeepEqual(body["Env"], []any{"EXPLICIT=kept", "EMPTY=", "ADDED=a=b"}) {
		t.Fatal("image environment did not preserve explicit settings", err)
	}
	for _, env := range []any{[]any{"=bad"}, []any{"invalid"}, []any{"A=1", "A=2"}, []any{false}, "A=1"} {
		if applyImageDefaults(body, recoveryObject{"Env": env}) == nil {
			t.Error("accepted ambiguous image environment")
		}
	}
}

func TestReplicaPortBindingsOnlyNormalizeEmptyMaps(t *testing.T) {
	nets := recoveryObject{"Networks": recoveryObject{"bridge": recoveryObject{"NetworkID": "n"}}}
	old := recoveryObject{"HostConfig": recoveryObject{"NetworkMode": "bridge", "PortBindings": recoveryObject{}}, "NetworkSettings": nets}
	host := recoveryObject{"NetworkMode": "bridge", "PortBindings": nil}
	staged := recoveryObject{"Config": recoveryObject{}, "Image": "id", "HostConfig": host, "NetworkSettings": nets}
	if err := checkReplicaConfig(old, staged, recoveryObject{}, "id"); err != nil {
		t.Fatal(err)
	}
	for _, bindings := range []any{[]any{}, recoveryObject{"80/tcp": []any{recoveryObject{"HostPort": "8181"}}}} {
		host["PortBindings"] = bindings
		if checkReplicaConfig(old, staged, recoveryObject{}, "id") == nil {
			t.Fatal("accepted port drift")
		}
	}
}

func TestPodmanRejectsPortDriftBeforeReplacement(t *testing.T) {
	published := recoveryObject{"create_config": recoveryObject{"ports": recoveryObject{"80/tcp": []any{"127.0.0.1", json.Number("8080")}}}}
	unpublished := recoveryObject{"create_config": recoveryObject{}}
	for _, pair := range [][2]recoveryObject{{published, unpublished}, {unpublished, published}} {
		if _, err := (&Engine{}).podmanReplacementBody(t.Context(), pair[0], pair[1], ""); err != ErrWorkloadChanged {
			t.Fatal("expected port drift rejection", err)
		}
	}
}

func TestPodmanBridgeEvidence(t *testing.T) {
	nets := recoveryObject{"web": recoveryObject{}, "db": recoveryObject{}}
	config := recoveryObject{"CreateCommand": []any{"podman", "run", "--network=web:alias=api,mac=custom,ip=10.1.2.3", "--network", "db", "nginx", "app", "--ip", "test"}, "Cmd": []any{"app", "--ip", "test"}}
	policies := podmanBridgePolicies(config, nets)
	if policies["web"] != "ipv4+mac" || policies["db"] != "dynamic" || podmanBridgePolicies(nil, nets)["web"] != "observed" {
		t.Fatal(policies)
	}
	id := strings.Repeat("a", 64)
	ep := recoveryObject{"NetworkID": id}
	net := recoveryObject{"network_mode": "bridge", "dynamic_bridge": true, "endpoints": recoveryObject{"web": ep}}
	snap := recoveryObject{"network_config": net}
	if podmanBridgeID(snap, "web") != id {
		t.Fatal("missing network identity")
	}
	ep["IPAMConfig"] = recoveryObject{"IPv4Address": "10.1.2.3"}
	if podmanBridgeID(snap, "web") != "" {
		t.Fatal("ignored conflicting IPAM evidence")
	}
}

func TestPodmanBridgeOptions(t *testing.T) {
	id := strings.Repeat("a", 64)
	var network podmanBridgeNetwork
	raw := `{"ipam_options":{"driver":"host-local"},"subnets":[{"subnet":"10.0.1.0/24","gateway":"10.0.1.1"},{"subnet":"fd42::/64"}],"containers":{
		"` + id + `":{"interfaces":{"eth1":{"subnets":[{"ipnet":"10.0.1.2/24"}]}}},
		"peer":{"interfaces":{"eth0":{"mac_address":"02:00:00:00:00:ff","subnets":[{"ipnet":"10.0.1.3/24"},{"ipnet":"fd42::3/64"}]}}}}}`
	if err := json.Unmarshal([]byte(raw), &network); err != nil {
		t.Fatal(err)
	}
	ep := recoveryObject{"address_policy": "observed", "ipv4_address": "10.0.1.2", "ipv6_address": "fd42::2", "mac_address": "02:00:00:00:00:02", "aliases": []any{"web"}}
	options, err := network.options(ep, id)
	encoded, _ := json.Marshal(options)
	if err != nil || string(encoded) != `{"aliases":["web"],"interface_name":"eth1","static_ips":["10.0.1.2","fd42::2"],"static_mac":"02:00:00:00:00:02"}` {
		t.Fatal(string(encoded), err)
	}
	for _, conflict := range [][2]string{
		{"ipv4_address", "10.0.1.3"}, {"ipv6_address", "fd42::3"}, {"mac_address", "02:00:00:00:00:FF"},
		{"ipv4_address", "10.0.1.1"}, {"ipv4_address", "10.0.2.2"}, {"mac_address", "01:00:00:00:00:01"}, {"mac_address", ""},
	} {
		key := conflict[0]
		original := ep[key]
		ep[key] = conflict[1]
		if _, err := network.options(ep, id); err == nil {
			t.Fatal("accepted invalid binding", conflict)
		}
		ep[key] = original
	}
	ep["address_policy"] = "dynamic"
	if out, err := network.options(ep, id); err != nil || out["static_ips"] != nil || out["static_mac"] != nil {
		t.Fatal("pinned a dynamic address", err)
	}
}

func TestPodmanSignalEncoding(t *testing.T) {
	for _, signal := range []any{json.Number("3"), "SIGQUIT"} {
		cfg := recoveryObject{"name": "fixture", "stop_signal": signal}
		body, err := podmanRecoveryBody(recoveryObject{"create_config": cfg}, "sha256:"+strings.Repeat("b", 64), "v2")
		if err != nil || body["stop_signal"] != int64(3) {
			t.Fatal("signal not preserved", err)
		}
	}
	for _, signal := range []any{json.Number("0"), json.Number("65"), "UNKNOWN"} {
		if _, err := podmanStopSignal(signal); err == nil {
			t.Fatal("invalid signal accepted")
		}
	}
}
