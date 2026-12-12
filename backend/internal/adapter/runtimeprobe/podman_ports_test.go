package runtimeprobe

import (
	"encoding/json"
	"os"
	"testing"
)

func TestStoppedSlirpEndpoint(t *testing.T) {
	ep := map[string]any{"NetworkID": "slirp4netns", "EndpointID": "", "Gateway": "", "GlobalIPv6Address": "", "GlobalIPv6PrefixLen": json.Number("0"), "IPAMConfig": nil, "IPAddress": "", "IPPrefixLen": json.Number("0"), "IPv6Gateway": "", "Links": nil, "MacAddress": "", "DriverOpts": nil}
	nets := map[string]any{"slirp4netns": ep}
	if !stoppedSlirpEndpoint(nets) {
		t.Fatal("stopped endpoint not recognized")
	}
	for key, value := range map[string]any{"Aliases": []any{"web"}, "IPAMConfig": map[string]any{"IPv4Address": "10.0.2.20"}, "NetworkID": "other", "IPAddress": "10.0.2.15"} {
		old, ok := ep[key]
		ep[key] = value
		if stoppedSlirpEndpoint(nets) {
			t.Fatalf("accepted changed %s", key)
		}
		if ok {
			ep[key] = old
		} else {
			delete(ep, key)
		}
	}
	nets["other"] = map[string]any{}
	if stoppedSlirpEndpoint(nets) {
		t.Fatal("accepted additional network")
	}
}
func TestPodmanPublishedPorts(t *testing.T) {
	pair := func(ip string, p string) []any { return []any{ip, json.Number(p)} }
	m, e := podmanPublishedPorts(map[string]any{"80/tcp": []any{pair("127.0.0.1", "33001"), pair("::1", "33002")}, "53/udp": pair("", "5353")})
	if e != nil || len(m) != 3 || obj(m[0])["protocol"] != "udp" || obj(m[0])["host_ip"] != nil || obj(m[1])["host_ip"] != "127.0.0.1" || obj(m[2])["host_ip"] != "::1" {
		t.Fatal(m, e)
	}
	for _, v := range []map[string]any{{"80/tcp": pair("127.0.0.1", "0")}, {"65536/tcp": pair("", "1")}, {"80/bogus": pair("", "1")}, {"80/tcp": pair("localhost", "1")}, {"80/tcp": []any{pair("::1", "42"), pair("::1", "65536")}}} {
		if m, e := podmanPublishedPorts(v); e == nil || m != nil {
			t.Fatal("accepted ambiguous mapping", v)
		}
	}
}

// Compare captured create intent with the native engine's separately reported live forwarding rule.
func TestDedicatedPodmanPublishedPort(t *testing.T) {
	file := os.Getenv("RT_NATIVE_PORT_INSPECT")
	if file == "" {
		t.Skip("requires isolated Podman port fixture")
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.UseNumber()
	var live map[string]any
	if err = dec.Decode(&live); err != nil {
		t.Fatal(err)
	}
	snap, err := engineReviewSnapshot("podman", live, text(obj(live["Config"])["Image"]), nil)
	if err != nil {
		t.Fatal(err)
	}
	port := os.Getenv("RT_NATIVE_HOST_PORT")
	if port == "" {
		t.Fatal("missing independent host port")
	}
	pair, ok := obj(obj(snap["create_config"])["ports"])["8080/tcp"].([]any)
	if !ok || len(pair) != 2 || pair[0] != "127.0.0.1" || pair[1] != json.Number(port) {
		t.Fatalf("capture did not preserve loopback forwarding: %#v vs %s", pair, port)
	}
	mappings, err := podmanPublishedPorts(obj(snap["create_config"])["ports"])
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(mappings)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(os.Getenv("RT_NATIVE_PORT_OUTPUT"), b, 0600); err != nil {
		t.Fatal(err)
	}
}
