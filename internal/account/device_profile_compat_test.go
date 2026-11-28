package account

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDeviceProfileLegacyBindingAtCapacity(t *testing.T) {
	path := filepath.Join(t.TempDir(), deviceBindingsFile)
	state := deviceBindingsState{Version: deviceBindingsVersion, Bindings: map[string]string{}}
	for i := range maxDeviceBindings {
		key := bindingKey(fmt.Sprintf("fixture-binding-%d", i))
		state.Bindings[key] = fmt.Sprint(100000000 + i)
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := loadGuestDeviceBindings(path)
	if err != nil {
		t.Fatal(err)
	}
	if inv, ok := db.inventoryForID("100000000"); !ok || inv != (deviceInventory{}) {
		t.Fatal("legacy binding fabricated a diagnostic field")
	}
	if id, err := db.GetOrAllocateDeviceID("fixture-binding-0"); err != nil || id != "100000000" {
		t.Fatal("existing enrollment stopped working at capacity")
	}
	if _, err := db.GetOrAllocateDeviceID("one-extra"); err == nil {
		t.Fatal("accepted an unreadable number of bindings")
	}
	bytes, err := os.ReadFile(path)
	if err != nil || string(bytes) != string(raw) {
		t.Fatal("refused allocation changed the file")
	}
	p := DeviceProfile{OS: "FixtureOS", MemoryMiB: 1024}
	err = db.updateInventory("fixture-binding-0", func(old deviceInventory) (deviceInventory, error) {
		return old.withProfile(p, time.Unix(1720000000, 0))
	})
	if err != nil {
		t.Fatal(err)
	}
	db, err = loadGuestDeviceBindings(path)
	if err != nil {
		t.Fatal(err)
	}
	if inv, ok := db.inventoryForID("100000000"); !ok || inv.Profile == nil || *inv.Profile != p || inv.LastActiveIP != "" {
		t.Fatal("new profile not readable at capacity")
	}
}

func TestDeviceProfileCorruptBindingLeftIntact(t *testing.T) {
	for _, tc := range []struct {
		name  string
		bound bool
		inv   deviceInventory
	}{
		{"orphan", false, deviceInventory{LastActiveIP: "192.0.2.9"}},
		{"broadcast", true, deviceInventory{LastActiveIP: "255.255.255.255"}},
		{"mapped", true, deviceInventory{LastActiveIP: "::ffff:192.0.2.8"}},
		{"missing-report-date", true, deviceInventory{Profile: &DeviceProfile{OS: "Test"}}},
		{"spurious-report-date", true, deviceInventory{LastActiveIP: "192.0.2.8", ReportedAt: 10}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := bindingKey("synthetic-binding")
			path := filepath.Join(t.TempDir(), deviceBindingsFile)
			st := deviceBindingsState{Version: deviceBindingsVersion, Bindings: map[string]string{}, Inventory: map[string]deviceInventory{key: tc.inv}}
			if tc.bound {
				st.Bindings[key] = "165043217"
			}
			raw, err := json.Marshal(st)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err = loadGuestDeviceBindings(path); err == nil {
				t.Fatal("accepted invalid persisted profile")
			}
			after, err := os.ReadFile(path)
			if err != nil || string(after) != string(raw) {
				t.Fatal("modified invalid original")
			}
		})
	}
}
