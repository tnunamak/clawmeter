package tray

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sync"
	"time"
)

// starRepoSlug is the repository the Settings item stars.
const starRepoSlug = "tnunamak/clawmeter"

const (
	// starCheckTimeout bounds the whole check: gh on PATH, auth, and the
	// starred lookup. Past it the item stays hidden.
	starCheckTimeout = 5 * time.Second
	// starWriteTimeout bounds the one click that stars the repository.
	starWriteTimeout = 15 * time.Second
	// starRecheckAfter is how old a check may get before Settings or a
	// status refresh runs it again.
	starRecheckAfter = 10 * time.Minute
)

// ghRunner runs gh with args and returns what it wrote to stdout and stderr.
type ghRunner func(ctx context.Context, args ...string) (stdout, stderr []byte, err error)

// starRepo decides whether Settings offers "Star clawmeter on GitHub". It
// shells out to gh only; it never reads or stores a token.
type starRepo struct {
	run      ghRunner
	lookPath func(string) (string, error)
	timeout  time.Duration
	now      func() time.Time
	setShown func(shown bool)

	mu        sync.Mutex
	checking  bool
	checkedAt time.Time
	starring  bool

	// Order visibility updates without holding mu while setShown takes the tray render lock.
	renderMu sync.Mutex
	starred  bool // guarded by renderMu; a successful click keeps the item hidden for the session
}

func newStarRepo(setShown func(shown bool)) *starRepo {
	return &starRepo{
		run:      runGH,
		lookPath: exec.LookPath,
		timeout:  starCheckTimeout,
		now:      time.Now,
		setShown: setShown,
	}
}

// Check finds out whether to offer the star item and applies the answer. It
// blocks for up to the check timeout, so callers run it in a goroutine. A
// check that is already running makes this a no-op.
func (r *starRepo) Check() {
	r.mu.Lock()
	if r.checking {
		r.mu.Unlock()
		return
	}
	r.checking = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.checking = false
		r.checkedAt = r.now()
		r.mu.Unlock()
	}()

	offer := r.offer()

	r.renderMu.Lock()
	defer r.renderMu.Unlock()
	r.setShown(offer && !r.starred)
}

// RecheckIfStale runs Check again when the last check is older than
// starRecheckAfter. Callers run it in a goroutine.
func (r *starRepo) RecheckIfStale() {
	r.mu.Lock()
	stale := !r.checking && !r.checkedAt.IsZero() && r.now().Sub(r.checkedAt) > starRecheckAfter
	r.mu.Unlock()
	if stale {
		r.Check()
	}
}

// Star stars the repository as the gh user. On success it hides the item for
// the rest of the session. On failure it leaves the item shown and returns
// an actionable reason that is safe to log and display.
func (r *starRepo) Star() error {
	r.mu.Lock()
	if r.starring {
		r.mu.Unlock()
		return nil
	}
	r.starring = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.starring = false
		r.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), starWriteTimeout)
	defer cancel()
	// Name github.com: with GH_HOST set to a company server, gh would
	// otherwise ask that server, and could star another repository of
	// the same name there.
	_, stderr, err := r.run(ctx, "api", "--hostname", "github.com", "-X", "PUT", "user/starred/"+starRepoSlug)

	if err != nil {
		return errors.New(ghReason(err, stderr))
	}
	r.renderMu.Lock()
	defer r.renderMu.Unlock()
	r.starred = true
	r.setShown(false)
	return nil
}

// offer reports whether gh is installed, signed in, and the repository is not
// starred yet. Any other outcome, including an error or a timeout, is false.
func (r *starRepo) offer() bool {
	if _, err := r.lookPath("gh"); err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()
	if _, _, err := r.run(ctx, "auth", "status", "--hostname", "github.com"); err != nil {
		return false
	}
	// gh api exits 0 on 204 (starred) and 1 with "HTTP 404" on 404 (not starred).
	_, stderr, err := r.run(ctx, "api", "--hostname", "github.com", "user/starred/"+starRepoSlug)
	if err == nil {
		return false
	}
	return bytes.Contains(stderr, []byte("HTTP 404"))
}

var ghHTTPStatus = regexp.MustCompile(`\bHTTP ([1-5][0-9]{2})\b`)

// ghReason turns a known error or HTTP status into safe text. Never display raw
// stderr or exec errors: either can include credentials or private file paths.
func ghReason(err error, stderr []byte) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "GitHub CLI timed out. Wait a moment, then try again."
	case errors.Is(err, context.Canceled):
		return "GitHub CLI request was canceled. Try the star action again."
	case errors.Is(err, exec.ErrNotFound):
		return "Install GitHub CLI (gh), then try again."
	}
	if match := ghHTTPStatus.FindSubmatch(stderr); match != nil {
		status := string(match[1])
		switch status {
		case "401":
			return "GitHub needs you to sign in (HTTP 401). Run gh auth login, then try again."
		case "403":
			return "GitHub denied permission (HTTP 403). Check your account with gh auth status, then try again."
		case "404":
			return "GitHub couldn't find the repository (HTTP 404). Check your account with gh auth status, then try again."
		case "429":
			return "GitHub rate limited the request (HTTP 429). Wait a few minutes, then try again."
		}
		if status[0] == '5' {
			return "GitHub returned a server error (HTTP " + status + "). Wait a moment, then try again."
		}
	}
	return "GitHub CLI couldn't star the repository. Run gh auth status, then try again."
}

// runGH runs the gh on PATH and turns prompts off so a check cannot wait for input.
func runGH(ctx context.Context, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	hideGHWindow(cmd)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1")
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("gh %s: %w", args[0], ctx.Err())
	}
	return stdout.Bytes(), stderr.Bytes(), err
}
