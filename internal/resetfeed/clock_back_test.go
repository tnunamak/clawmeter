package resetfeed

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// A state saved while the clock ran ahead must not outrank what the feed says
// now, or a withdrawn announcement stays until real time catches up.
func TestStateSavedByAClockThatRanAheadIsReplaced(t *testing.T) {
	clock := &fakeClock{t: t0}
	fs := newFeedServer(t, okJSON(scheduledBody("evt_new", "scheduled", "regular",
		"2026-10-23T18:00:00Z", "2026-10-22T11:00:00Z", goodSource), `"new"`))
	client := &Client{BaseURL: fs.srv.URL, Path: filepath.Join(t.TempDir(), CacheFileName), Now: clock.Now}
	writeState(t, client.Path, stored{
		Version:       storeVersion,
		CheckedAt:     t0.Add(3 * time.Hour),
		NextRequestAt: t0.Add(3 * time.Hour),
		Announcement:  &Announcement{ID: "evt_old", ScheduledFor: t0.Add(30 * time.Hour), AnnouncedAt: t0, SourceURL: goodSource},
	})

	for range 2 {
		reading, err := client.Read(context.Background())
		if err != nil || reading.Announcement == nil || reading.Announcement.ID != "evt_new" {
			t.Fatalf("reading = %+v, %v; want the feed's answer", reading.Announcement, err)
		}
	}
	if got := readState(t, client.Path); got.Announcement == nil || got.Announcement.ID != "evt_new" || !got.CheckedAt.Equal(t0) {
		t.Fatalf("saved state = %+v, want the feed's answer", got)
	}
	if fs.count() != 1 {
		t.Fatalf("%d requests, want the second read to reuse the first", fs.count())
	}
}
