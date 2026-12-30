package claudeweb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/tnunamak/clawmeter/internal/openaicredits"
)

const extensionAddress = "127.0.0.1:17344"
const devExtensionID = "hfpaojbfhfofabcaappnobhbfddeckjm"

// ExtensionOrigins admits the fixed unpacked extension.
var ExtensionOrigins = []string{"chrome-extension:" + "//" + devExtensionID}

// ExtensionState records a browser sign-out without any account identity.
type ExtensionState struct {
	Status string    `json:"status"`
	At     time.Time `json:"at"`
}

func extensionStatePath() (string, error) {
	dir, err := stateDir()
	return filepath.Join(dir, "claude-api-extension.json"), err
}

// ReadExtensionState returns the most recent sign-out, or an empty state.
func ReadExtensionState() (ExtensionState, error) {
	path, err := extensionStatePath()
	if err != nil {
		return ExtensionState{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return ExtensionState{}, nil
	}
	if err != nil {
		return ExtensionState{}, err
	}
	var state ExtensionState
	if json.Unmarshal(data, &state) != nil || state.Status != "signed_out" || state.At.IsZero() {
		return ExtensionState{}, fmt.Errorf("invalid extension state")
	}
	return state, nil
}

func writeExtensionState(state ExtensionState) error {
	path, err := extensionStatePath()
	if err != nil {
		return err
	}
	if state.Status == "" {
		err = os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return writePrivateFile(path, data)
}

func extensionContactPath() (string, error) {
	dir, err := stateDir()
	return filepath.Join(dir, "claude-extension-contact.json"), err
}

func recordExtensionContact(now time.Time) error {
	path, err := extensionContactPath()
	if err != nil {
		return err
	}
	data, err := json.Marshal(struct {
		At time.Time `json:"at"`
	}{now})
	if err != nil {
		return err
	}
	return writePrivateFile(path, data)
}

// LastExtensionContact is when the browser extension last reached Clawmeter,
// or the zero time if it never has.
func LastExtensionContact() time.Time {
	path, err := extensionContactPath()
	if err != nil {
		return time.Time{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}
	}
	var contact struct {
		At time.Time `json:"at"`
	}
	if json.Unmarshal(data, &contact) != nil {
		return time.Time{}
	}
	return contact.At
}

// ListenExtension opens the port the browser extension sends to.
func ListenExtension() (net.Listener, error) {
	listener, err := net.Listen("tcp4", extensionAddress)
	if err != nil {
		return nil, fmt.Errorf("start Claude extension: %w", err)
	}
	return listener, nil
}

// ServeExtension receives browser polls until ctx is cancelled. saved reports
// each stored reading; a Result without resets is an API credit reading.
// token reads the pairing token from this user's extension folder, or ""
// when there is none.
func ServeExtension(ctx context.Context, listener net.Listener, accounts func() []Account, saved func(Result), token func() (string, error), openAISaved ...func()) error {
	if err := ctx.Err(); err != nil {
		_ = listener.Close()
		return err
	}
	server := &http.Server{
		Handler: ExtensionHandler(accounts, saved, token, openAISaved...), ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second,
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			stop, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if server.Shutdown(stop) != nil {
				_ = server.Close()
			}
		case <-done:
		}
	}()
	err := server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

type extensionResetsPayload struct {
	ObservedAt   string         `json:"observed_at"`
	Organization string         `json:"organization"`
	Grants       []grantPayload `json:"grants"`
	// NextCreditAt is optional; a value that is not an RFC 3339 string is ignored.
	NextCreditAt any `json:"next_credit_at"`
}

// ExtensionHandler serves the extension's readings. It admits only the
// extension's origin on the loopback address, paired with this user's folder;
// saved and token are as for ServeExtension.
func ExtensionHandler(accounts func() []Account, saved func(Result), token func() (string, error), openAISaved ...func()) http.Handler {
	var mu sync.Mutex
	var contactWritten time.Time
	var openAIStore *openaicredits.Store
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != extensionAddress {
			http.Error(w, "not allowed", http.StatusForbidden)
			return
		}
		// A POST, not a GET: Brave (Chromium) sends the extension's Origin on a POST but
		// not on a GET, and admit needs that Origin.
		if r.URL.Path == "/v1/account-freshness" {
			if !admit(w, r, http.MethodPost, ExtensionOrigins...) {
				return
			}
			if paired, err := checkPairing(r.Header.Get("Clawmeter-Token"), token); err != nil {
				http.Error(w, msgSaveFailed, http.StatusInternalServerError)
				return
			} else if !paired {
				http.Error(w, "this extension is paired with another user's Clawmeter", http.StatusUnauthorized)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			serveAccountFreshness(w, accounts, openAIStore, time.Now())
			return
		}
		if !admit(w, r, http.MethodPost, ExtensionOrigins...) {
			return
		}
		if r.URL.Path != "/v1/api-credits" && r.URL.Path != "/v1/resets" && r.URL.Path != "/v1/status" && r.URL.Path != "/v1/openai-api-credits" && r.URL.Path != "/v1/duet-bonus" {
			http.NotFound(w, r)
			return
		}
		if paired, err := checkPairing(r.Header.Get("Clawmeter-Token"), token); err != nil {
			http.Error(w, msgSaveFailed, http.StatusInternalServerError)
			return
		} else if !paired {
			http.Error(w, "this extension is paired with another user's Clawmeter", http.StatusUnauthorized)
			return
		}
		bodyLimit := int64(maxBodyBytes)
		if r.URL.Path == "/v1/openai-api-credits" {
			bodyLimit = 256 * 1024
		}
		r.Body = http.MaxBytesReader(w, r.Body, bodyLimit)
		defer r.Body.Close()
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var trailing any
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		if r.URL.Path == "/v1/openai-api-credits" {
			// Reuse the receiver's loopback, origin, pairing and body limits.
			// No vendor response or credential crosses this boundary.
			var payload openaicredits.Snapshot
			if decoder.Decode(&payload) != nil || decoder.Decode(&trailing) != io.EOF || payload.Validate() != nil {
				rejectReading(w, msgUnreadable, nil)
				return
			}
			if openAIStore == nil {
				var err error
				openAIStore, err = openaicredits.New()
				if err != nil {
					http.Error(w, msgSaveFailed, http.StatusInternalServerError)
					return
				}
			}
			if err := openAIStore.Save(payload, now); err != nil {
				rejectReading(w, msgUnreadable, err)
				return
			}
			acknowledgeSavedReading(w)
			for _, notify := range openAISaved {
				if notify != nil {
					notify()
				}
			}
			return
		}
		// Any reading, even one Clawmeter drops, shows the extension is
		// installed; the tray stops suggesting it. The time is written at
		// most once a minute.
		if now.Sub(contactWritten) >= time.Minute && recordExtensionContact(now) == nil {
			contactWritten = now
		}
		var result Result
		if r.URL.Path == "/v1/duet-bonus" {
			var payload extensionDuetPayload
			if decoder.Decode(&payload) != nil || decoder.Decode(&trailing) != io.EOF {
				http.Error(w, msgUnreadable, http.StatusBadRequest)
				return
			}
			if err := saveDuet(payload, accounts, now); errors.Is(err, errDuetIgnored) {
				w.Header().Set("Clawmeter-Reading", "ignored")
				w.WriteHeader(http.StatusNoContent)
				return
			} else if errors.Is(err, errDuetInvalid) {
				rejectReading(w, msgUnreadable, err)
				return
			} else if err != nil {
				http.Error(w, msgSaveFailed, http.StatusInternalServerError)
				return
			}
			acknowledgeSavedReading(w)
			if saved != nil {
				saved(Result{Duet: true})
			}
			return
		} else if r.URL.Path == "/v1/resets" {
			var payload extensionResetsPayload
			if decoder.Decode(&payload) != nil || decoder.Decode(&trailing) != io.EOF || payload.Organization == "" || payload.Grants == nil {
				http.Error(w, msgUnreadable, http.StatusBadRequest)
				return
			}
			observedAt, err := extensionObservedAt(payload.ObservedAt, now)
			if err != nil {
				rejectReading(w, msgUnreadable, err)
				return
			}
			// Which grants are usable is decided on this computer's clock; the
			// browser's time only dates the reading.
			inventory, err := activeGrantExpiries(payload.Grants, now)
			if err != nil {
				http.Error(w, msgUnreadable, http.StatusBadRequest)
				return
			}
			// The browser may be signed in to organizations Clawmeter does
			// not track; those readings are dropped.
			var matches []Account
			if accounts != nil {
				for _, account := range accounts() {
					if account.OrgUUID == payload.Organization && validResetCreditsTarget(account.Key) {
						matches = append(matches, account)
					}
				}
			}
			if len(matches) != 1 {
				// The header tells the extension's popup the account is not
				// in Clawmeter; a saved reading carries none.
				w.Header().Set("Clawmeter-Reading", "ignored")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			// A delayed reading, for example from another browser profile,
			// must not replace a newer one.
			if saved, err := ReadSummaryFor(matches[0].Key); err == nil && saved.ObservedAt.After(observedAt) {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			salt, err := randomHex()
			if err != nil {
				http.Error(w, msgSaveFailed, http.StatusInternalServerError)
				return
			}
			summary := GrantSummary{Credits: inventory.Weekly, FableCredits: inventory.Fable, Typed: !inventory.Untyped, ObservedAt: observedAt, ResetCreditsTarget: matches[0].Key, MatchSalt: salt, MatchHash: AccountHash(salt, payload.Organization),
				NextCreditAt: parseNextCreditAt(payload.NextCreditAt)}
			if WriteSummary(summary) != nil {
				http.Error(w, msgSaveFailed, http.StatusInternalServerError)
				return
			}
			result.Resets = summary
		} else if r.URL.Path == "/v1/status" {
			var payload struct {
				Status   string          `json:"status"`
				Failures json.RawMessage `json:"failures"`
				// Pool and ObservedAt come with no_credits alone.
				Pool       *string `json:"pool"`
				ObservedAt *string `json:"observed_at"`
			}
			if decoder.Decode(&payload) != nil || decoder.Decode(&trailing) != io.EOF {
				http.Error(w, "invalid status", http.StatusBadRequest)
				return
			}
			if payload.Status == "no_credits" {
				if payload.Failures != nil || payload.Pool == nil || !poolIDPattern.MatchString(*payload.Pool) || payload.ObservedAt == nil {
					http.Error(w, "invalid status", http.StatusBadRequest)
					return
				}
				observedAt, err := extensionObservedAt(*payload.ObservedAt, now)
				if err != nil {
					rejectReading(w, "invalid status", err)
					return
				}
				// An older answer, for example from another browser profile,
				// must not replace a newer one.
				at, balance := savedAPICredits(*payload.Pool, now)
				newer := at.After(observedAt)
				if !newer && retireAPICreditPool(*payload.Pool, observedAt) != nil {
					http.Error(w, msgSaveFailed, http.StatusInternalServerError)
					return
				}
				_ = clearUnread(*payload.Pool, observedAt)
				acknowledgeSavedReading(w)
				// The tray redraws only when a balance was taken away.
				if balance && !newer && saved != nil {
					saved(Result{})
				}
				return
			}
			if payload.Pool != nil || payload.ObservedAt != nil {
				http.Error(w, "invalid status", http.StatusBadRequest)
				return
			}
			if payload.Status == "unread" {
				entries, err := decodeUnread(payload.Failures, now, true)
				if err != nil {
					http.Error(w, "invalid status", http.StatusBadRequest)
					return
				}
				if mergeUnread(entries, now) != nil {
					http.Error(w, msgSaveFailed, http.StatusInternalServerError)
					return
				}
				// A diagnostic is not a reading and must not refresh its observation.
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if payload.Status != "signed_out" || payload.Failures != nil {
				http.Error(w, "invalid status", http.StatusBadRequest)
				return
			}
			// A signed-out check cannot name an organization, but old derived
			// diagnostic notes can still expire. Do not change delivery status.
			_ = mergeUnread(nil, now)
			if writeExtensionState(ExtensionState{Status: payload.Status, At: now}) != nil {
				http.Error(w, msgSaveFailed, http.StatusInternalServerError)
				return
			}
		} else {
			var payload creditsPayload
			if decoder.Decode(&payload) != nil || decoder.Decode(&trailing) != io.EOF {
				http.Error(w, msgConsoleUnreadable, http.StatusBadRequest)
				return
			}
			observedAt, err := extensionObservedAt(payload.ObservedAt, now)
			if err != nil {
				rejectReading(w, msgConsoleUnreadable, err)
				return
			}
			pool, err := payload.pool(observedAt)
			if err != nil {
				http.Error(w, msgConsoleUnreadable, http.StatusBadRequest)
				return
			}
			if link := payload.Link; link != nil {
				pool.Plan, pool.MonthlyCredit = link.Plan, link.MonthlyCredit
				var matches []Account
				if accounts != nil && link.Organization != "" {
					for _, account := range accounts() {
						if account.OrgUUID == link.Organization && validResetCreditsTarget(account.Key) {
							matches = append(matches, account)
						}
					}
				}
				if len(matches) == 1 {
					salt, err := randomHex()
					if err != nil {
						http.Error(w, msgSaveFailed, http.StatusInternalServerError)
						return
					}
					pool.LinkedTarget, pool.LinkSalt, pool.LinkHash = matches[0].Key, salt, AccountHash(salt, link.Organization)
				}
			}
			if pool.Validate() != nil {
				http.Error(w, msgConsoleUnreadable, http.StatusBadRequest)
				return
			}
			// A delayed reading must not replace a newer answer.
			if at, _ := savedAPICredits(pool.Pool, now); at.After(pool.ObservedAt) {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if WriteAPICreditPool(pool) != nil {
				http.Error(w, msgSaveFailed, http.StatusInternalServerError)
				return
			}
			// Do not make a real reading fail because an optional diagnostic could not be cleared.
			_ = clearUnread(pool.Pool, pool.ObservedAt)
		}
		acknowledgeSavedReading(w)
		if saved != nil {
			saved(result)
		}
	})
}

// accountFreshness is one account the popup may need to name because its
// numbers are old or missing. It carries no balance and no organization ID:
// only where the reading came from, the name the popup already shows for the
// account, and how old the reading is. AgeSeconds is null when there is no
// reading yet.
type accountFreshness struct {
	Source     string `json:"source"`
	Name       string `json:"name"`
	AgeSeconds *int64 `json:"age_seconds"`
	Live       bool   `json:"live"`
}

func freshnessEntry(source, name, fallback string, observed *time.Time, now time.Time) accountFreshness {
	if name == "" {
		name = fallback
	}
	entry := accountFreshness{Source: source, Name: name}
	if observed != nil {
		age := int64(now.Sub(*observed) / time.Second)
		if age < 0 {
			age = 0
		}
		entry.AgeSeconds = &age
		entry.Live = age <= 300
	}
	return entry
}

// gatherAccountFreshness reads every saved reading the popup names. A retired
// pool, a local account with no summary yet and an OpenAI store that was never
// created are missing readings, not failures. Any saved reading that cannot be
// read fails the whole answer, so the popup never sees a partial list. Nothing
// here writes.
func gatherAccountFreshness(accounts func() []Account, openAIStore *openaicredits.Store, now time.Time) ([]accountFreshness, error) {
	entries := make([]accountFreshness, 0)
	pools, err := apiCreditInventory()
	if err != nil {
		return nil, err
	}
	for _, pool := range pools {
		entries = append(entries, freshnessEntry("api_credits", pool.Name, "Claude Console organization", &pool.ObservedAt, now))
	}
	if accounts != nil {
		for _, account := range accounts() {
			summary, err := ReadSummaryFor(account.Key)
			if errors.Is(err, os.ErrNotExist) {
				entries = append(entries, freshnessEntry("resets", account.Label, "Claude account", nil, now))
				continue
			}
			if err != nil {
				return nil, err
			}
			entries = append(entries, freshnessEntry("resets", account.Label, "Claude account", &summary.ObservedAt, now))
		}
	}
	store := openAIStore
	if store == nil {
		// Read the store the way openaiapi.read() does, without creating
		// it: a store that was never created holds no snapshots.
		base, err := os.UserCacheDir()
		if err != nil {
			return nil, err
		}
		store = &openaicredits.Store{Dir: filepath.Join(base, "clawmeter", "openai-api-credits")}
	}
	snapshots, err := store.Inventory()
	if err != nil {
		return nil, err
	}
	for _, snapshot := range snapshots {
		var observed *time.Time
		if snapshot.Credits != nil {
			observed = &snapshot.Credits.ObservedAt
		}
		entries = append(entries, freshnessEntry("openai", snapshot.Name, "OpenAI organization", observed, now))
	}
	return entries, nil
}

func serveAccountFreshness(w http.ResponseWriter, accounts func() []Account, openAIStore *openaicredits.Store, now time.Time) {
	entries, err := gatherAccountFreshness(accounts, openAIStore, now)
	if err != nil {
		http.Error(w, msgReadFailed, http.StatusInternalServerError)
		return
	}
	body, err := json.Marshal(struct {
		Accounts []accountFreshness `json:"accounts"`
	}{entries})
	if err != nil {
		http.Error(w, msgReadFailed, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}

// The reading is already durably saved. Flush the response before notifying
// the tray; a slow refresh must not turn a successful save into a timeout.
// Keep the existing synchronous callback ordering and bounds.
func acknowledgeSavedReading(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
	_ = http.NewResponseController(w).Flush()
}

func parseNextCreditAt(value any) *time.Time {
	text, ok := value.(string)
	if !ok {
		return nil
	}
	next, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return nil
	}
	return &next
}

var errObservationClock = errors.New("observation time outside the accepted interval")

func rejectReading(w http.ResponseWriter, message string, err error) {
	status := "rejected"
	if errors.Is(err, errObservationClock) || errors.Is(err, openaicredits.ErrObservationClock) {
		status = "clock"
	}
	w.Header().Set("Clawmeter-Reading", status)
	http.Error(w, message, http.StatusBadRequest)
}

func extensionObservedAt(value string, now time.Time) (time.Time, error) {
	observed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil || observed.IsZero() {
		return time.Time{}, errors.New("invalid observation time")
	}
	if observed.After(now.Add(time.Minute)) || observed.Before(now.Add(-5*time.Minute)) {
		return time.Time{}, errObservationClock
	}
	return observed, nil
}
