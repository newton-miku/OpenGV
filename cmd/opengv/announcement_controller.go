package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"opengv/internal/account"
	"opengv/internal/desktopui"
	"opengv/internal/messagestate"
)

const announcementPoll = 5 * time.Minute
const announcementRefreshGap = 2 * time.Second

const announcementReadError = "本机已读状态保存失败。可在公告详情中重试。"

type announcementReader interface {
	Load() (map[string]uint64, error)
	Save([]messagestate.Mark, []string) (map[string]uint64, error)
}

type announcementRead struct {
	mark    messagestate.Mark
	visible []string
}

func attachAnnouncements(ctx context.Context, w *mygo.Window, inbox *desktopui.AnnouncementInbox, devHTTP bool) func() {
	if strings.TrimSpace(accountServerURL) == "" {
		return func() {}
	}
	c, err := account.NewClient(accountServerURL, devHTTP)
	if err != nil {
		return func() {}
	}
	var store announcementReader
	config, configErr := os.UserConfigDir()
	exe, exeErr := os.Executable()
	if configErr == nil && exeErr == nil {
		if s, err := messagestate.New(filepath.Join(config, "OpenGV"), filepath.Dir(exe), accountServerURL); err == nil {
			store = s
		}
	}
	return bindAnnouncements(ctx, inbox, desktopui.Updater(w), c.FetchAnnouncements, store)
}

// The UI owns the view and callbacks. Public fetches and local receipt writes
// are independent, so a slow request cannot stall a read or the window.
func bindAnnouncements(parent context.Context, inbox *desktopui.AnnouncementInbox, update func(func()),
	fetch func(context.Context, string) (account.AnnouncementFeed, error), store announcementReader) func() {
	ctx, cancel := context.WithCancel(parent)
	post := func(f func()) {
		if ctx.Err() == nil {
			update(func() {
				if ctx.Err() == nil {
					f()
				}
			})
		}
	}
	refresh := make(chan struct{}, 1)
	inbox.Status = "正在获取公告…"
	inbox.OnRefresh = func() {
		if ctx.Err() == nil {
			select {
			case refresh <- struct{}{}:
			default:
			}
		}
	}
	var workers sync.WaitGroup
	workers.Go(func() {
		runAnnouncementFeed(ctx, refresh, fetch, func(items []desktopui.AnnouncementItem, status string) {
			post(func() { inbox.Items, inbox.Status = items, status })
		}, func() { post(func() {}) })
	})
	if store == nil {
		inbox.ReadStatus = "本机已读状态存储不可用。"
	} else {
		receipts := make(chan announcementRead, 128)
		inbox.OnRead = func(id string, version uint64) {
			if ctx.Err() != nil || inbox.Read[id] >= version {
				return
			}
			now := time.Now()
			read := announcementRead{mark: messagestate.Mark{ID: id, Version: version}}
			found := false
			for _, n := range inbox.Items {
				if !n.Deadline.IsZero() && !now.Before(n.Deadline) {
					continue
				}
				read.visible = append(read.visible, n.ID)
				found = found || n.ID == id && n.Version == version
			}
			if found {
				select {
				case receipts <- read:
				default:
					inbox.ReadStatus = announcementReadError
				}
			}
		}
		workers.Go(func() {
			read, err := store.Load()
			if err != nil {
				post(func() { inbox.ReadStatus = "本机已读记录读取失败。" })
			} else {
				post(func() { inbox.Read = read })
			}
			// Publish fresh immutable snapshots, never mutate a map the UI holds.
			save := func(r announcementRead) {
				if read[r.mark.ID] >= r.mark.Version {
					return
				}
				next, err := store.Save([]messagestate.Mark{r.mark}, r.visible)
				if err != nil {
					post(func() { inbox.ReadStatus = announcementReadError })
					return
				}
				read = next
				post(func() { inbox.Read, inbox.ReadStatus = next, "" })
			}
			for {
				select {
				case r := <-receipts:
					save(r)
				case <-ctx.Done():
					// Closing the UI still flushes explicitly opened items.
					for {
						select {
						case r := <-receipts:
							save(r)
						default:
							return
						}
					}
				}
			}
		})
	}
	return func() { cancel(); workers.Wait() }
}

func runAnnouncementFeed(ctx context.Context, refresh <-chan struct{},
	fetch func(context.Context, string) (account.AnnouncementFeed, error),
	publish func([]desktopui.AnnouncementItem, string), redraw func()) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	nextFetch, lastFetch := time.Now(), time.Time{}
	var items []desktopui.AnnouncementItem
	var expiryTimers []*time.Timer
	stopExpiry := func() {
		for _, timer := range expiryTimers {
			timer.Stop()
		}
		expiryTimers = nil
	}
	defer stopExpiry()
	etag := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-refresh:
			at := time.Now()
			if earliest := lastFetch.Add(announcementRefreshGap); at.Before(earliest) {
				at = earliest
			}
			if at.Before(nextFetch) {
				nextFetch = at
				timer.Reset(time.Until(at))
			}
		case <-timer.C:
			if ctx.Err() != nil {
				return
			}
			lastFetch = time.Now()
			feed, err := fetch(ctx, etag)
			status, interval := "", announcementPoll
			switch {
			case errors.Is(err, account.ErrAnnouncementsUnavailable):
				etag, items = "", nil
				stopExpiry()
				status, interval = err.Error(), 30*time.Minute
			case err != nil:
				status = "公告刷新失败，保留本次已获取的内容。"
			case !feed.NotModified:
				items, etag = announcementItems(items, feed, time.Now()), feed.ETag
				stopExpiry()
				for _, n := range items {
					if !n.Deadline.IsZero() && time.Until(n.Deadline) > 0 {
						expiryTimers = append(expiryTimers, time.AfterFunc(time.Until(n.Deadline), redraw))
					}
				}
			}
			publish(items, status)
			nextFetch = time.Now().Add(interval)
			timer.Reset(time.Until(nextFetch))
		}
	}
}

func announcementItems(previous []desktopui.AnnouncementItem, feed account.AnnouncementFeed, received time.Time) []desktopui.AnnouncementItem {
	byID := make(map[string]desktopui.AnnouncementItem, len(previous))
	for _, n := range previous {
		byID[n.ID] = n
	}
	items := make([]desktopui.AnnouncementItem, 0, len(feed.Announcements))
	for _, n := range feed.Announcements {
		item := desktopui.AnnouncementItem{ID: n.ID, Version: n.Version, Title: n.Title, Body: n.Body, PublishedAt: n.PublishedAt}
		if n.ExpiresAt != nil {
			item.ExpiresAt = *n.ExpiresAt
			item.Deadline = received.Add(n.ExpiresAt.Sub(feed.ServerTime))
			if p := byID[n.ID]; p.Version == item.Version && !p.Deadline.IsZero() && p.Deadline.Before(item.Deadline) {
				item.Deadline = p.Deadline
			}
		}
		items = append(items, item)
	}
	return items
}
