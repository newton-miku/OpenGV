package account

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strconv"
	"sync"
)

const (
	deviceBindingsFile    = "device-bindings.json"
	deviceBindingsVersion = 1
	maxDeviceBindings     = 4096
)

// deviceBindingsState is the on-disk form of guest device bindings. Keys are
// SHA-256 hex digests so the installation secret never lands in plaintext.
type deviceBindingsState struct {
	Version   int                        `json:"version"`
	Bindings  map[string]string          `json:"bindings"`
	Inventory map[string]deviceInventory `json:"inventory,omitempty"` // same hashed binding keys, never bearer tokens
}

// GuestDeviceBinding maps an installation credential to a persistent
// nine-digit device number so a restart keeps the same number.
type GuestDeviceBinding struct {
	mu        sync.RWMutex
	path      string
	byInstall map[string]string
	inventory map[string]deviceInventory
}

// NewGuestDeviceBinding creates an in-memory binding store without persistence.
func NewGuestDeviceBinding() *GuestDeviceBinding {
	return &GuestDeviceBinding{byInstall: make(map[string]string)}
}

// loadGuestDeviceBindings restores the persisted map. A missing file starts
// empty; a damaged file is reported instead of being replaced.
func loadGuestDeviceBindings(path string) (*GuestDeviceBinding, error) {
	gdb := &GuestDeviceBinding{path: path, byInstall: make(map[string]string)}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return gdb, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, maxDirectorySize+1))
	if err != nil {
		return nil, err
	}
	var state deviceBindingsState
	if len(body) > maxDirectorySize || json.Unmarshal(body, &state) != nil {
		return nil, errors.New("invalid device bindings; original file was not modified")
	}
	if state.Version != deviceBindingsVersion || len(state.Bindings) > maxDeviceBindings {
		return nil, errors.New("invalid device bindings; original file was not modified")
	}
	ids := make(map[string]bool, len(state.Bindings))
	for key, id := range state.Bindings {
		if len(key) != 64 || !validDeviceID(id) || ids[id] {
			return nil, errors.New("invalid device bindings; original file was not modified")
		}
		if _, err := hex.DecodeString(key); err != nil {
			return nil, errors.New("invalid device bindings; original file was not modified")
		}
		gdb.byInstall[key] = id
		ids[id] = true
	}
	for key, inv := range state.Inventory {
		if _, exists := gdb.byInstall[key]; !exists || !inv.valid() {
			return nil, errors.New("invalid guest device inventory; original file was not modified")
		}
	}
	gdb.inventory = state.Inventory
	return gdb, nil
}

func bindingKey(installID string) string {
	sum := sha256.Sum256([]byte(installID))
	return hex.EncodeToString(sum[:])
}

// GetOrAllocateDeviceID returns the persisted number for this installation or
// allocates and persists a new unused one.
func (gdb *GuestDeviceBinding) GetOrAllocateDeviceID(installID string) (string, error) {
	key := bindingKey(installID)
	gdb.mu.Lock()
	defer gdb.mu.Unlock()
	if id, ok := gdb.byInstall[key]; ok {
		return id, nil
	}
	// Never publish a binding file that the startup reader would reject.
	// Existing bindings remain usable when the directory is full.
	if len(gdb.byInstall) >= maxDeviceBindings {
		return "", errors.New("device binding capacity reached")
	}
	id, err := gdb.nextIDLocked()
	if err != nil {
		return "", err
	}
	gdb.byInstall[key] = id
	if err := gdb.saveLocked(); err != nil {
		delete(gdb.byInstall, key)
		return "", err
	}
	return id, nil
}

func (gdb *GuestDeviceBinding) nextIDLocked() (string, error) {
	used := make(map[string]bool, len(gdb.byInstall))
	for _, id := range gdb.byInstall {
		used[id] = true
	}
	for range 256 {
		var raw [4]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return "", err
		}
		n := uint64(binary.BigEndian.Uint32(raw[:])) % 900000000
		id := strconv.FormatUint(n+100000000, 10)
		if !used[id] {
			return id, nil
		}
	}
	return "", errors.New("无法分配设备编号")
}

// ReleaseDeviceID removes a binding, for example when the receiver is retired.
func (gdb *GuestDeviceBinding) ReleaseDeviceID(installID string) {
	key := bindingKey(installID)
	gdb.mu.Lock()
	defer gdb.mu.Unlock()
	id, ok := gdb.byInstall[key]
	if !ok {
		return
	}
	inv, hadInventory := gdb.inventory[key]
	delete(gdb.byInstall, key)
	delete(gdb.inventory, key)
	if err := gdb.saveLocked(); err != nil {
		gdb.byInstall[key] = id
		if hadInventory {
			gdb.inventory[key] = inv
		}
	}
}

// IDsInUse reports every bound number.
func (gdb *GuestDeviceBinding) IDsInUse() []string {
	gdb.mu.RLock()
	defer gdb.mu.RUnlock()
	ids := make([]string, 0, len(gdb.byInstall))
	for _, id := range gdb.byInstall {
		ids = append(ids, id)
	}
	return ids
}

func (gdb *GuestDeviceBinding) saveLocked() error {
	if gdb.path == "" {
		return nil
	}
	state := deviceBindingsState{Version: deviceBindingsVersion, Bindings: gdb.byInstall, Inventory: gdb.inventory}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(state); err != nil {
		return err
	}
	if buf.Len() > maxDirectorySize {
		return errors.New("device bindings size limit reached")
	}
	return writePrivateFile(gdb.path, buf.Bytes(), ".device-bindings-*.tmp")
}
