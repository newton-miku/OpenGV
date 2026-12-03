package main

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"sync"

	"opengv/internal/account"
	"opengv/internal/accountsession"
	"opengv/internal/desktopui"
)

// Without explicit opt-in, the guest label is restored only from local storage.
func registerGuestIDLookup(fs *flag.FlagSet) *bool {
	return fs.Bool("guest-id-lookup", false, "向账户服务查询访客设备号，不开启远程协助接收（默认仅使用本地号码记录）")
}

func guestIDReservation(api *account.Client, online bool) func(context.Context, *account.ViewKey) (string, error) {
	if !online {
		return nil
	}
	return api.ReserveGuestDeviceID
}

// The public label has its own lifecycle. This controller has no ability to
// open a receiver, generate a code, announce a LAN ID or obtain a lease.
type guestDisplayIdentity struct {
	ctx     context.Context
	page    *desktopui.AccountPage
	post    func(func())
	key     func() (*account.ViewKey, error)
	reserve func(context.Context, *account.ViewKey) (string, error)
	load    func(publicKey string) (string, error)
	save    func(publicKey, id string) error

	cancel   context.CancelFunc // UI thread only
	lastSave chan struct{}      // UI thread orders writes without waiting for DPAPI/disk
	workers  sync.WaitGroup
}

func newGuestDisplayIdentity(ctx context.Context, page *desktopui.AccountPage, post func(func()), key func() (*account.ViewKey, error), origin string, reserve func(context.Context, *account.ViewKey) (string, error)) *guestDisplayIdentity {
	i := &guestDisplayIdentity{ctx: ctx, page: page, post: post, key: key, reserve: reserve}
	dir, err := os.UserConfigDir()
	if err == nil {
		slot := filepath.Join(dir, "OpenGV", "guest-display")
		i.load = func(pub string) (string, error) { return accountsession.LoadGuestDisplayID(slot, origin, pub) }
		i.save = func(pub, id string) error { return accountsession.SaveGuestDisplayID(slot, origin, pub, id) }
	}
	return i
}

// Schedule from the UI thread only, after rejecting superseded operations.
func (i *guestDisplayIdentity) persist(pub, id string) {
	if i == nil || i.save == nil || !desktopDeviceID(id) {
		return
	}
	prev, done := i.lastSave, make(chan struct{})
	i.lastSave = done
	i.workers.Go(func() {
		defer close(done)
		if prev != nil {
			<-prev
		}
		_ = i.save(pub, id) // persistence is optional; neither success nor failure changes access
	})
}

func (i *guestDisplayIdentity) stop() {
	if i != nil && i.cancel != nil {
		i.cancel()
		i.cancel = nil
	}
}

// Retry only when a transition interrupted startup before there was a number.
func (i *guestDisplayIdentity) retryIfUnknown() {
	if i != nil && i.page.Desktop.GuestDisplayID == "" {
		i.lookup()
	}
}

// Always restore the matching local label first. A nil reserve means cache-only:
// an empty or unreadable cache never triggers a network request.
func (i *guestDisplayIdentity) lookup() {
	if i == nil || i.ctx.Err() != nil || i.cancel != nil || i.page.Username != "" || i.page.Desktop.Guest.Enabled {
		return
	}
	ctx, cancel := context.WithCancel(i.ctx)
	i.cancel = cancel
	post := func(f func()) {
		i.post(func() {
			if ctx.Err() == nil && i.page.Username == "" && !i.page.Desktop.Guest.Enabled {
				f()
			}
		})
	}
	i.workers.Go(func() {
		defer post(i.stop)
		key, err := i.key()
		if err != nil || key == nil || ctx.Err() != nil {
			return
		}
		pub := key.Public()
		var cached string
		if i.load != nil {
			if id, err := i.load(pub); err == nil && desktopDeviceID(id) {
				cached = id
				post(func() {
					if i.page.Desktop.GuestDisplayID == "" { // disk may lag a newer in-memory lease
						i.page.Desktop.GuestDisplayID = id
					}
				})
			}
		}
		if i.reserve != nil && ctx.Err() == nil {
			if id, err := i.reserve(ctx, key); err == nil && desktopDeviceID(id) {
				post(func() {
					i.page.Desktop.GuestDisplayID = id
					if id != cached {
						i.persist(pub, id)
					}
				})
			}
		}
	})
}
