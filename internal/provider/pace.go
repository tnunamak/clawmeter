package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// NotDueError is how a provider reports that it sent no request, because this
// machine already asked with the same login a moment ago. It is not a failure:
// the reading that request brought is in the shared usage cache.
type NotDueError struct {
	// Next is when the login may be asked about again.
	Next time.Time
	// login is the claim key of the login that was asked about.
	login string
}

func (e *NotDueError) Error() string {
	return notDuePrefix + ", next try " + nextTryLabel(e.Next, backoffNow())
}

// notDuePrefix starts the Error of every reading FetchSource built from a NotDueError.
const notDuePrefix = "asked a moment ago"

// IsNotDue reports whether data stands for a request that was not sent because
// the login was asked about a moment ago. Callers show the last reading as it
// is: nothing was refused, so nothing makes it stale but its own age.
func IsNotDue(data *UsageData) bool {
	return data != nil && strings.HasPrefix(data.Error, notDuePrefix)
}

// askRecord holds which login one FetchUsage call asked with, or was told is
// not due. FetchProvidersParallel uses it to know that two fetches concern the
// same login, whatever happened to the credentials file in between.
type askRecord struct {
	asked  string    // claim key of the login a request was allowed for
	notDue string    // claim key of the login that was asked about a moment ago
	next   time.Time // when a source that was not due may be asked again
}

type askRecordKey struct{}

func withAskRecord(ctx context.Context, record *askRecord) context.Context {
	return context.WithValue(ctx, askRecordKey{}, record)
}

// askRecordFrom returns the record ctx carries, or a throwaway one.
func askRecordFrom(ctx context.Context) *askRecord {
	if record, ok := ctx.Value(askRecordKey{}).(*askRecord); ok {
		return record
	}
	return &askRecord{}
}

func notDueData(p Provider, notDue *NotDueError) *UsageData {
	return &UsageData{
		Provider: p.Name(), SourceID: SourceID(p), SourceLabel: SourceLabel(p),
		FetchedAt: time.Now(),
		Error:     notDue.Error(),
	}
}

// ClaimRequest claims the right to send one request with a login, for the whole
// machine. A provider whose service allows each login few requests calls it right
// before sending. While another claim for the login is younger than spacing, it
// returns a *NotDueError and the provider sends nothing.
//
// The claim is recorded before the request, not after the answer. The tray, the
// command line and scripts all ask on their own schedule, and none of them, a
// forced refresh included, can add a request that another has just sent.
//
// The claim is keyed by a hash of the login's token, because that is what the
// service counts by. A renewed login starts with its own allowance, so it may be
// asked about at once. The token itself is never stored.
//
// sent takes the request's error. A request that never reached the service used
// none of the allowance, so sent gives its claim back, and a machine that comes
// back online is not made to wait.
//
// If the record cannot be locked or written, nothing can coordinate the request,
// and it is allowed.
//
// ctx is the one FetchUsage was given. It tells FetchProvidersParallel which
// login the reading belongs to.
func ClaimRequest(ctx context.Context, service, token string, spacing time.Duration) (sent func(error), err error) {
	noop := func(error) {}
	if spacing <= 0 {
		return noop, nil
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(service+"\x00"+token)))
	record := askRecordFrom(ctx)
	unlock, locked := lockBackoff()
	defer unlock()
	if !locked {
		record.asked = key
		return noop, nil
	}
	now := backoffNow()
	asked := loadAsked()
	// A time in the future comes from a clock that was since set back. It says
	// nothing about how long ago the request was.
	if at, ok := asked[key]; ok && !at.After(now) && now.Sub(at) < spacing {
		return noop, &NotDueError{Next: at.Add(spacing), login: key}
	}
	for other, at := range asked {
		if at.After(now) || now.Sub(at) > askedKept {
			delete(asked, other)
		}
	}
	record.asked = key
	asked[key] = now
	if !saveAsked(asked) {
		return noop, nil
	}
	return func(err error) {
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			releaseClaim(key, now)
		}
	}, nil
}

// askedKept is how long a claim stays on file. Logins are renewed every few
// hours, so claims of old tokens would otherwise pile up. It only has to exceed
// every spacing.
const askedKept = 24 * time.Hour

// releaseClaim forgets the claim made at the given time. A later claim stays.
func releaseClaim(key string, at time.Time) {
	unlock, locked := lockBackoff()
	defer unlock()
	if !locked {
		return
	}
	asked := loadAsked()
	if !asked[key].Equal(at) {
		return
	}
	delete(asked, key)
	saveAsked(asked)
}

// askedPath is the one file that holds, by login hash, when each login was last
// asked about. Every read and write of it holds the backoff lock.
func askedPath() (string, error) {
	dir, err := backoffDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "asked.json"), nil
}

func loadAsked() map[string]time.Time {
	asked := map[string]time.Time{}
	path, err := askedPath()
	if err != nil {
		return asked
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &asked) != nil || asked == nil {
		return map[string]time.Time{}
	}
	return asked
}

func saveAsked(asked map[string]time.Time) bool {
	path, err := askedPath()
	return err == nil && replaceJSON(path, asked)
}
