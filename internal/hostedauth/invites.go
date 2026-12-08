package hostedauth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
)

// Roles an invite can carry.
const (
	RoleUser     = "user"
	RoleOperator = "operator"
)

// DefaultReloadInterval is how often Watch polls the file's mtime.
const DefaultReloadInterval = 2 * time.Second

// ErrNotInvited is returned when an identity has no usable invite.
var ErrNotInvited = errors.New("not invited")

// Invite is one allowlist entry.
type Invite struct {
	Email string `toml:"email"`
	// Sub pins the entry to one provider subject. A pinned entry matches on
	// Sub alone, so a different account with the same email is rejected.
	Sub string `toml:"sub"`
	// Expires is a date (YYYY-MM-DD); the invite is valid through the end of
	// that day, UTC. Zero means no expiry.
	Expires time.Time `toml:"expires"`
	Role    string    `toml:"role"`
}

type inviteFile struct {
	Epoch   int64    `toml:"epoch"`
	Invites []Invite `toml:"invite"`
}

// invites is an immutable parsed snapshot of the file.
type invites struct {
	epoch   int64
	bySub   map[string]Invite
	byEmail map[string]Invite // unpinned entries only
	count   int
}

// Allowlist is the operator's invite list, loaded from a TOML file:
//
//	epoch = 1
//	[[invite]]
//	email = "a@example.com"
//	sub = "1234"          # optional pin
//	expires = 2027-01-31  # optional
//	role = "user"         # "user" (default) or "operator"
//
// Reload swaps the whole snapshot atomically; an invalid file never replaces
// the last good one.
type Allowlist struct {
	path string
	cur  atomic.Pointer[invites]
	log  *slog.Logger
	now  func() time.Time

	lastMod  time.Time
	lastSize int64
	// statFailing is set while the file can't be stat'd, so an outage is
	// logged once rather than every tick.
	statFailing bool
}

// LoadAllowlist reads path. Unlike a later reload, an invalid or empty file
// is an error here: there is no good list to fall back to.
func LoadAllowlist(path string, log *slog.Logger) (*Allowlist, error) {
	if log == nil {
		log = slog.Default()
	}
	a := &Allowlist{path: path, log: log, now: time.Now}
	snap, fi, err := a.read()
	if err != nil {
		return nil, err
	}
	if snap.count == 0 {
		return nil, fmt.Errorf("invites file %s has no entries", path)
	}
	a.cur.Store(snap)
	a.lastMod, a.lastSize = fi.ModTime(), fi.Size()
	return a, nil
}

func (a *Allowlist) read() (*invites, os.FileInfo, error) {
	fi, err := os.Stat(a.path)
	if err != nil {
		return nil, nil, err
	}
	var f inviteFile
	md, err := toml.DecodeFile(a.path, &f)
	if err != nil {
		return nil, nil, fmt.Errorf("parse %s: %w", a.path, err)
	}
	if u := md.Undecoded(); len(u) > 0 {
		return nil, nil, fmt.Errorf("parse %s: unknown key %q", a.path, u[0].String())
	}
	snap := &invites{epoch: f.Epoch, bySub: map[string]Invite{}, byEmail: map[string]Invite{}}
	seenEmail := map[string]bool{}
	for i, inv := range f.Invites {
		addr, err := mail.ParseAddress(inv.Email)
		if err != nil || addr.Address != inv.Email {
			return nil, nil, fmt.Errorf("invite %d: invalid email %q", i+1, inv.Email)
		}
		inv.Email = strings.ToLower(inv.Email)
		switch inv.Role {
		case "":
			inv.Role = RoleUser
		case RoleUser, RoleOperator:
		default:
			return nil, nil, fmt.Errorf("invite %d (%s): role must be %q or %q", i+1, inv.Email, RoleUser, RoleOperator)
		}
		if seenEmail[inv.Email] {
			return nil, nil, fmt.Errorf("invite %d: duplicate email %s", i+1, inv.Email)
		}
		seenEmail[inv.Email] = true
		if inv.Sub != "" {
			if _, dup := snap.bySub[inv.Sub]; dup {
				return nil, nil, fmt.Errorf("invite %d (%s): duplicate sub %q", i+1, inv.Email, inv.Sub)
			}
			snap.bySub[inv.Sub] = inv
		} else {
			snap.byEmail[inv.Email] = inv
		}
		snap.count++
	}
	return snap, fi, nil
}

// Reload re-reads the file. On any error the last good list stays in force,
// the error is logged and also returned.
func (a *Allowlist) Reload() error {
	snap, fi, err := a.read()
	if err == nil && snap.count == 0 {
		err = fmt.Errorf("invites file %s has no entries", a.path)
	}
	if err != nil {
		a.log.Error("invites: reload failed; keeping last good list", "err", err)
		return err
	}
	old := a.cur.Swap(snap)
	a.lastMod, a.lastSize = fi.ModTime(), fi.Size()
	a.log.Info("invites: reloaded", "entries", snap.count, "epoch", snap.epoch, "previous_entries", old.count)
	return nil
}

// Watch reloads on SIGHUP and when the file's mtime or size changes, until
// ctx is done. A failed reload is retried only when the file changes again.
func (a *Allowlist) Watch(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultReloadInterval
	}
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-hup:
			_ = a.Reload()
		case <-t.C:
			a.reloadIfChanged()
		}
	}
}

func (a *Allowlist) reloadIfChanged() {
	fi, err := os.Stat(a.path)
	if err != nil {
		// Missing file (e.g. mid-rename): keep serving the last good list.
		if !a.statFailing {
			a.statFailing = true
			a.log.Error("invites: stat failed; keeping last good list", "err", err)
		}
		return
	}
	recovered := a.statFailing
	a.statFailing = false
	if !recovered && fi.ModTime().Equal(a.lastMod) && fi.Size() == a.lastSize {
		return
	}
	// Record the attempt either way so a bad file is logged once, not every tick.
	a.lastMod, a.lastSize = fi.ModTime(), fi.Size()
	_ = a.Reload()
}

// Epoch is the current revocation epoch; plug into Config.Epoch.
func (a *Allowlist) Epoch() int64 { return a.cur.Load().epoch }

func (a *Allowlist) lookup(sub, email string) (Invite, bool) {
	s := a.cur.Load()
	if inv, ok := s.bySub[sub]; ok {
		return inv, true
	}
	inv, ok := s.byEmail[strings.ToLower(email)]
	return inv, ok
}

func (a *Allowlist) active(inv Invite) bool {
	if inv.Expires.IsZero() {
		return true
	}
	end := time.Date(inv.Expires.Year(), inv.Expires.Month(), inv.Expires.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
	return a.now().Before(end)
}

// Authorize is for Config.Authorize: it admits a verified identity that has a
// live invite. Unpinned matches also need email_verified.
func (a *Allowlist) Authorize(id Identity) error {
	inv, ok := a.lookup(id.Subject, id.Email)
	if !ok {
		return ErrNotInvited
	}
	if inv.Sub == "" && !id.EmailVerified {
		return ErrNotInvited
	}
	if !a.active(inv) {
		return fmt.Errorf("%w: invite expired", ErrNotInvited)
	}
	if inv.Sub == "" {
		// No server-side storage: the operator copies this into the file.
		a.log.Info("invites: first sign-in for unpinned invite; add this sub to pin it", "email", inv.Email, "sub", id.Subject)
	}
	return nil
}

// Revalidate is for Config.Revalidate: it re-checks a session against the
// current list, so removal or expiry applies on the next request.
func (a *Allowlist) Revalidate(s Session) error {
	inv, ok := a.lookup(s.Sub, s.Email)
	if !ok {
		return ErrNotInvited
	}
	if inv.Sub != "" && inv.Sub != s.Sub {
		return ErrNotInvited
	}
	if !a.active(inv) {
		return fmt.Errorf("%w: invite expired", ErrNotInvited)
	}
	return nil
}

// Role returns the invite role for a session, or "" if it has no live invite.
func (a *Allowlist) Role(s Session) string {
	if a.Revalidate(s) != nil {
		return ""
	}
	inv, _ := a.lookup(s.Sub, s.Email)
	return inv.Role
}
