package account

import "maps"

// Pending diagnostic updates are detached until the private file commits.
// The caller holds s.mu; guest storage always nests its own lock inside s.mu.
type inventoryChange func(deviceInventory) (deviceInventory, error)

func (s *Server) updateAccountInventoryLocked(e enrollment, change inventoryChange) error {
	u, ok := s.data.Users[e.username]
	if !ok {
		return ErrSession
	}
	d, ok := u.Devices[e.installation]
	if !ok {
		return ErrSession
	}
	old := inventoryValue(d.Inventory)
	next, err := change(old)
	if err != nil || next == old {
		return err
	}
	if !next.valid() {
		return ErrService
	}
	d.Inventory = &next
	u.Devices = maps.Clone(u.Devices)
	u.Devices[e.installation] = d
	return s.save(s.data.withUser(e.username, u))
}

func (gdb *GuestDeviceBinding) updateInventory(installID string, change inventoryChange) error {
	k := bindingKey(installID)
	gdb.mu.Lock()
	defer gdb.mu.Unlock()
	if _, exists := gdb.byInstall[k]; !exists {
		return ErrSession
	}
	old, had := gdb.inventory[k]
	next, err := change(old)
	if err != nil || next == old {
		return err
	}
	if !next.valid() {
		return ErrService
	}
	if gdb.inventory == nil {
		gdb.inventory = make(map[string]deviceInventory)
	}
	gdb.inventory[k] = next
	if err := gdb.saveLocked(); err != nil {
		if had {
			gdb.inventory[k] = old
		} else {
			delete(gdb.inventory, k)
		}
		return err
	}
	return nil
}

func (gdb *GuestDeviceBinding) recordProfilePeer(installID, ip string) error {
	if ip == "" {
		return nil
	}
	return gdb.updateInventory(installID, func(v deviceInventory) (deviceInventory, error) {
		v.LastActiveIP = ip
		return v, nil
	})
}

// The public ID is a lookup index for the admin only, not a write capability.
func (gdb *GuestDeviceBinding) inventoryForID(id string) (deviceInventory, bool) {
	gdb.mu.RLock()
	defer gdb.mu.RUnlock()
	for k, n := range gdb.byInstall {
		if n == id {
			return gdb.inventory[k], true
		}
	}
	return deviceInventory{}, false
}
