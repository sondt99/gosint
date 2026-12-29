package pgstore

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// How often one account may be scanned into this store.
//
// The store keeps a history of an account now rather than its newest scan
// alone, which means a write no longer takes away about as much as it adds.
// Without a cap, one account scanned in a loop would fill the store by
// itself, and the history of every other account would be what paid for it.
//
// It is a cap on the ACCOUNT and not on the visitor. Which visitor asked is
// not what makes a scan worth keeping, and a deployment that counted
// visitors would need to decide what a visitor is, which is an address, which
// is a thing people share and change. Counting the account needs no such
// decision and is the number the history is made of: three readings of one
// account in a day is already more than that account changes.
//
// The deployment has a separate throttle on how often one visitor may spend
// its GitHub allowance. The two answer different questions and both apply.
const (
	// ScansPerDay is how many scans of one account the store will take in
	// DayWindow.
	ScansPerDay = 3
	// DayWindow is the stretch that is counted. It rolls rather than resetting
	// at midnight: a reader is told the minute the next scan becomes possible,
	// which a calendar day cannot say without also saying whose midnight, and
	// a window that resets lets six scans through either side of it.
	DayWindow = 24 * time.Hour
)

// ErrTooSoon is returned when an account has been scanned ScansPerDay times
// inside DayWindow. Nothing was written. It always arrives as a
// *TooSoonError, which carries the numbers and the time it comes back.
var ErrTooSoon = errors.New("pgstore: that account has been scanned enough for now")

// TooSoonError is ErrTooSoon with what was counted behind it, so whoever
// words the refusal for a person can say when to come back.
type TooSoonError struct {
	Login string
	// Used is how many scans of the account are inside the window, and Limit
	// is how many it may have.
	//
	// Used is only a count when UsedRead is true. The refusal itself stands
	// either way: it came from the database's own condition, not from this
	// number.
	Used     int
	UsedRead bool
	Limit    int
	// NextAt is when the oldest of those leaves the window, which is the
	// first moment another scan is possible. Zero when that is not known.
	NextAt time.Time
}

func (e *TooSoonError) Error() string {
	when := "shortly"
	if !e.NextAt.IsZero() {
		when = e.NextAt.UTC().Format("15:04 MST on 2 Jan 2006")
	}
	if !e.UsedRead {
		// How many there have been could not be read back. Printing the
		// limit in its place would state a count nobody measured, inside
		// the one package whose job is to not do that.
		return fmt.Sprintf("pgstore: %s has had as many scans in the last %s as this deployment keeps, so the next one is possible at %s. "+
			"How many there have been could not be read back", e.Login, DayWindow, when)
	}
	return fmt.Sprintf("pgstore: %s has been scanned %d times in the last %s, which is the most this deployment keeps; the next one is possible at %s",
		e.Login, e.Used, DayWindow, when)
}

// Unwrap makes errors.Is(err, ErrTooSoon) true for every TooSoonError.
func (e *TooSoonError) Unwrap() error { return ErrTooSoon }

// The window is counted on created_at and not on finished_at, here and in
// the condition the write carries: it is about how often this store was
// written to, which is when the row arrived. A report carrying an old
// finished_at, because a scan was replayed or a clock was wrong, must not be
// able to slip past the cap.

// dayInterval is the window in the form Postgres reads as an interval.
func dayInterval() string {
	return fmt.Sprintf("%d seconds", int64(DayWindow/time.Second))
}

// DayUsed reports how many scans of an account are inside the window and when
// the next one becomes possible.
//
// Asked before a scan starts, so a visitor is turned away before they have
// spent twenty six steps of somebody's GitHub allowance on a report that
// cannot be kept. The write makes the same check again, under a lock, because
// this answer is out of date the moment it is given.
func (s *Store) DayUsed(ctx context.Context, login string) (used int, nextAt time.Time, err error) {
	if !s.ready() {
		return 0, time.Time{}, ErrNotConfigured
	}
	if !ValidLogin(login) {
		return 0, time.Time{}, ErrNoRow
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := s.c.QueryOne(ctx, `SELECT count(*) AS used, min(created_at) AS oldest
		FROM scans WHERE login = $1 AND created_at > now() - $2::interval`, login, dayInterval())
	if err != nil {
		return 0, time.Time{}, err
	}
	used = r.num("used")
	if oldest := r.stamp("oldest"); !oldest.IsZero() {
		nextAt = oldest.Add(DayWindow)
	}
	return used, nextAt, nil
}

// tooSoon builds the refusal from a fresh count, for a write that was turned
// away by its own condition. The numbers are read again rather than guessed:
// the write failed on what the database held at that instant, and saying
// "three" when it holds four would be worse than saying nothing.
func (s *Store) tooSoon(ctx context.Context, login string) error {
	used, nextAt, err := s.DayUsed(ctx, login)
	if err != nil {
		// The count could not be read back. The refusal still stands, and it
		// is the part the caller has to act on. What is NOT known is how
		// many there have been, and filling that in with the limit stated
		// an unmeasured number as a measurement.
		return &TooSoonError{Login: login, Limit: ScansPerDay}
	}
	return &TooSoonError{Login: login, Used: used, UsedRead: true, Limit: ScansPerDay, NextAt: nextAt}
}
