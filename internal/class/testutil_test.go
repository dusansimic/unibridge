// SPDX-License-Identifier: BSD-2-Clause

package class

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

var update = flag.Bool("update", false, "rewrite golden files")

// tplinkCaps are the capabilities of the TL-SG108E driver.
func tplinkCaps() *modelv1.Capabilities {
	return &modelv1.Capabilities{
		Vlan_8021Q: true, VlanMax: 32, VlanIdMax: 4094, Pvid: true, PortEnable: true,
		PortSpeed: true, Mirror: true, LagStatic: true, MgmtVlan: true, PortNames: true, LagVlans: true,
	}
}

// identityMap maps UniFi ports 1..n to the same device ports.
func identityMap(n int32) PortMap {
	pm := PortMap{ProfilePorts: n, ToDevice: map[int32]int32{}, Uplink: n}
	for i := int32(1); i <= n; i++ {
		pm.ToDevice[i] = i
	}
	return pm
}

func ctx8() UnitContext {
	return UnitContext{Model: "US8", PortMap: identityMap(8), Caps: tplinkCaps(), MgmtVLAN: 1}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", path))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// toJSON renders a proto message as stable indented JSON.
func toJSON(t *testing.T, v any) []byte {
	t.Helper()
	norm := normalize(t, v)
	b, err := json.MarshalIndent(norm, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(b, '\n')
}

// normalize turns protos into generic JSON values so map keys are sorted.
func normalize(t *testing.T, v any) any {
	t.Helper()
	if m, ok := v.(proto.Message); ok {
		raw, err := protojson.MarshalOptions{EmitUnpopulated: false}.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		var out any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// checkGolden compares got with the golden file or rewrites it with -update.
func checkGolden(t *testing.T, rel string, got []byte) {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", rel)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if string(want) != string(got) {
		t.Errorf("golden mismatch for %s (run with -update after review)\n--- got ---\n%s", rel, got)
	}
}
