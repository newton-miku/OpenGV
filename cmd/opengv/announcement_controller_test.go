package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/desktopui"
	"opengv/internal/messagestate"
)

func TestAnnouncementControllerLocalReceipt(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	now := time.Now().UTC().Truncate(time.Second)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/v1/announcements" || r.ContentLength != 0 ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("announcement worker made a request other than a public feed GET")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"fixture-v1"`)
		w.Header().Set("Date", now.Format(http.TimeFormat))
		if r.Header.Get("If-None-Match") == `"fixture-v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string][]account.Announcement{"announcements": {
			{ID: id, Version: 1, Title: "Loopback fixture", Body: "Synthetic announcement", PublishedAt: now, UpdatedAt: now},
		}})
	}))
	defer srv.Close()
	api, err := account.NewClient(srv.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	config, install := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	open := func() (*desktopui.AnnouncementInbox, func(string, func() bool), func()) {
		t.Helper()
		s, err := messagestate.New(config, install, srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		updates := make(chan func(), 16)
		post := func(f func()) { updates <- f }
		inbox := &desktopui.AnnouncementInbox{}
		stop := bindAnnouncements(ctx, inbox, post, api.FetchAnnouncements, s)
		until := func(stage string, ok func() bool) {
			t.Helper()
			for !ok() {
				(awaitDesktopFixture(t, ctx, updates, stage))()
			}
		}
		return inbox, until, stop
	}
	inbox, until, stop := open()
	defer stop()
	until("first feed and local state", func() bool { return len(inbox.Items) == 1 && inbox.Read != nil })
	if len(inbox.Read) != 0 || requests.Load() != 1 {
		t.Fatal("fetching the announcement marked it read or sent another request")
	}
	inbox.OnRead(id, 2) // a stale callback for a version not visible in this view
	inbox.OnRead(id, 1)
	stop() // closing should drain the accepted receipt before returning
	if requests.Load() != 1 {
		t.Fatal("opening a detail made a network request")
	}
	inbox, until, stopReopened := open()
	defer stopReopened()
	until("new feed and local state", func() bool { return len(inbox.Items) == 1 && inbox.Read != nil })
	if inbox.Read[id] != 1 || len(inbox.Read) != 1 || requests.Load() != 2 {
		t.Fatal("receipt did not survive reopen through the independent local store")
	}
}

func TestAnnouncementDeadlineUsesServerTime(t *testing.T) {
	server := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	local := server.Add(11 * time.Hour)
	expires := server.Add(15 * time.Second)
	feed := account.AnnouncementFeed{ServerTime: server, Announcements: []account.Announcement{
		{ID: "fixture", Version: 1, ExpiresAt: &expires},
	}}
	items := announcementItems(nil, feed, local)
	want := local.Add(15 * time.Second)
	if len(items) != 1 || !items[0].Deadline.Equal(want) {
		t.Fatal("client wall clock affected expiry")
	}
	if next := announcementItems(items, feed, local.Add(time.Second)); !next[0].Deadline.Equal(want) {
		t.Fatal("refresh prolonged an unchanged announcement")
	}
}
