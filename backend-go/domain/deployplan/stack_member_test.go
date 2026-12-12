package deployplan

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestStackReplacementLabel(t *testing.T) {
	const label = "com.docker.compose.replace"
	const id = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	image := Object{"Id": "sha256:" + id, "Config": Object{}}
	labels := Object{"app": "keep"}
	inspect := Object{"Id": id, "Image": image["Id"], "HostConfig": Object{}, "Config": Object{"Labels": labels}}
	_, before, err := StackMemberConfiguration("web", Object{}, inspect, image, StackMemberPaths{})
	if err != nil {
		t.Fatal(err)
	}
	labels[label] = "web-1"
	live, after, err := StackMemberConfiguration("web", Object{}, inspect, image, StackMemberPaths{})
	if err != nil || !reflect.DeepEqual(before, after) || live["config"].(Object)["Labels"].(Object)[label] != "web-1" {
		t.Fatal("generated predecessor label must remain in live evidence only", err)
	}
	_, explicit, err := StackMemberConfiguration("web", Object{"labels": labels}, inspect, image, StackMemberPaths{})
	if err != nil || reflect.DeepEqual(before, explicit) {
		t.Fatal("explicit label was ignored", err)
	}
}

func TestStackMemberPortainerVersionedPaths(t *testing.T) {
	const root = "/data/compose/186"
	const entry = "docker-compose.yml"
	const id = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	paths := StackMemberPaths{186, root, entry}
	image := Object{"Id": "sha256:" + id, "Config": Object{}}
	project := func(t *testing.T, labels, spec, image Object, paths StackMemberPaths) Object {
		t.Helper()
		inspect := Object{"Id": id, "Image": image["Id"], "HostConfig": Object{}, "Config": Object{"Labels": labels}}
		live, overrides, err := StackMemberConfiguration("web", spec, inspect, image, paths)
		if err != nil {
			t.Fatal(err)
		}
		returnLabels := live["config"].(Object)["Labels"]
		if !reflect.DeepEqual(returnLabels, labels) {
			t.Fatal("live labels were rewritten")
		}
		return overrides["config"].(Object)["Labels"].(Object)
	}
	pair := func(dir, file string) Object {
		return Object{stackWorkingDir: dir, stackConfigFiles: file, "app": "keep"}
	}
	v1, v2 := root+"/v1", root+"/v2"
	before := project(t, pair(v1, v1+"/"+entry), nil, image, paths)
	after := project(t, pair(v2, v2+"/"+entry), nil, image, paths)
	otherStack := project(t, pair("/data/compose/187/v1", "/data/compose/187/v1/"+entry), nil, image, StackMemberPaths{187, "/data/compose/187", entry})
	if !reflect.DeepEqual(before, after) || after["app"] != "keep" || reflect.DeepEqual(before, otherStack) {
		t.Fatal("projection must ignore the version segment only")
	}
	for _, tc := range []struct {
		name         string
		labels, spec Object
		paths        StackMemberPaths
	}{
		{"missing detail", pair(v2, v2+"/"+entry), nil, StackMemberPaths{}},
		{"foreign stack ID", pair(v2, v2+"/"+entry), nil, StackMemberPaths{187, root, entry}},
		{"other detail path", pair(v2, v2+"/"+entry), nil, StackMemberPaths{186, v2, entry}},
		{"other detail entrypoint", pair(v2, v2+"/compose.yml"), nil, StackMemberPaths{186, root, "compose.yml"}},
		{"unversioned", pair(root, root+"/"+entry), nil, paths},
		{"wrong root", pair("/custom/186/v2", "/custom/186/v2/"+entry), nil, paths},
		{"other stack labels", pair("/data/compose/187/v2", "/data/compose/187/v2/"+entry), nil, paths},
		{"noncanonical version", pair(root+"/v02", root+"/v02/"+entry), nil, paths},
		{"nested version", pair(v2+"/nested", v2+"/nested/"+entry), nil, paths},
		{"different versions", pair(v1, v2+"/"+entry), nil, paths},
		{"different entrypoint", pair(v2, v2+"/compose.yml"), nil, paths},
		{"extra config file", pair(v2, v2+"/"+entry+","+v2+"/override.yml"), nil, paths},
		{"missing workdir", Object{stackConfigFiles: v2 + "/" + entry}, nil, paths},
		{"missing config file", Object{stackWorkingDir: v2}, nil, paths},
		{"explicit map label", pair(v2, v2+"/"+entry), Object{"labels": Object{stackWorkingDir: v2}}, paths},
		{"explicit list label", pair(v2, v2+"/"+entry), Object{"labels": []any{stackConfigFiles + "=" + v2 + "/" + entry}}, paths},
		{"interpolated list key", pair(v2, v2+"/"+entry), Object{"labels": []any{"${KEY}=value"}}, paths},
		{"label file", pair(v2, v2+"/"+entry), Object{"label_file": "labels.env"}, paths},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := project(t, tc.labels, tc.spec, image, tc.paths); !reflect.DeepEqual(got, tc.labels) || reflect.DeepEqual(got, before) {
				t.Fatal("unproven path labels were not preserved verbatim")
			}
		})
	}
	t.Run("image label", func(t *testing.T) {
		labels := pair(v2, v2+"/"+entry)
		labeledImage := Object{"Id": image["Id"], "Config": Object{"Labels": Object{stackConfigFiles: labels[stackConfigFiles]}}}
		if got := project(t, labels, nil, labeledImage, paths); !reflect.DeepEqual(got, labels) {
			t.Fatal("image-supplied paths must not be normalized as generated labels")
		}
	})
}

func TestReleasedStackMember(t *testing.T) {
	p := os.Getenv("RT_STACK_MEMBER")
	if p == "" {
		t.Skip("requires portainer-member oracle")
	}
	f, e := os.Open(p)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.UseNumber()
	var rows []struct {
		Label                                string
		Spec, Inspect, Image, Live, Override Object
	}
	if e = d.Decode(&rows); e != nil || len(rows) != 9 {
		t.Fatal("invalid oracle", e)
	}
	for _, r := range rows {
		t.Run(r.Label, func(t *testing.T) {
			live, override, e := StackMemberConfiguration("web", r.Spec, r.Inspect, r.Image, StackMemberPaths{})
			if (e != nil) != (r.Live == nil) || !reflect.DeepEqual(live, r.Live) || !reflect.DeepEqual(override, r.Override) {
				t.Fatal("native configuration differs from release", e)
			}
		})
	}
}
