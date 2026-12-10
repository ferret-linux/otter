package daemon

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"
)

// Scope states.
const (
	ScopeStarting = "starting"
	ScopeReady    = "ready"
	ScopeFailed   = "failed"
)

// Update types.
const (
	TypeSnapshot = "snapshot"
	TypeChange   = "change"
)

// queueSize bounds the changes waiting for one subscriber: one that falls
// further behind gets a fresh snapshot instead.
const queueSize = 64

// Row is one box as the daemons show it: otter list's row, with its
// manager, mode and ephemeral state (null for a normal box).
type Row struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	State     string          `json:"state"`
	Image     string          `json:"image"`
	Manager   string          `json:"manager"`
	Rootful   bool            `json:"rootful"`
	Ephemeral json.RawMessage `json:"ephemeral"`
	// OwnerUID and CreationToken are the box's labels, sent only by the
	// system daemon: the user daemon matches the box's records by them.
	OwnerUID      string `json:"owner_uid,omitempty"`
	CreationToken string `json:"creation_token,omitempty"`
}

// Key is the row's identity.
func (r Row) Key() Key { return Key{Manager: r.Manager, Rootful: r.Rootful, ID: r.ID} }

func (r Row) equal(o Row) bool {
	return r.ID == o.ID && r.Name == o.Name && r.State == o.State && r.Image == o.Image &&
		r.Manager == o.Manager && r.Rootful == o.Rootful && bytes.Equal(r.ephemeral(), o.ephemeral()) &&
		r.OwnerUID == o.OwnerUID && r.CreationToken == o.CreationToken
}

// IsEphemeral reports whether the row's box is ephemeral.
func (r Row) IsEphemeral() bool { return !bytes.Equal(r.ephemeral(), json.RawMessage("null")) }

// ephemeral is the row's ephemeral state, null when it has none.
func (r Row) ephemeral() json.RawMessage {
	if len(r.Ephemeral) == 0 {
		return json.RawMessage("null")
	}
	return r.Ephemeral
}

// Key names one box: its engine, mode and full ID.
type Key struct {
	Manager string `json:"manager"`
	Rootful bool   `json:"rootful"`
	ID      string `json:"id"`
}

// ScopeKey names one engine in one mode.
type ScopeKey struct {
	Manager string
	Rootful bool
}

// Scope is one engine in one mode as a daemon covers it.
type Scope struct {
	Manager          string     `json:"manager"`
	Rootful          bool       `json:"rootful"`
	State            string     `json:"state"`
	LastReconciledAt *time.Time `json:"last_reconciled_at"`
}

// Key is the scope's identity.
func (s Scope) Key() ScopeKey { return ScopeKey{Manager: s.Manager, Rootful: s.Rootful} }

// Update is a snapshot of every box, or a change: the rows added or
// changed, the boxes gone, and the scopes whose state changed, with the
// errors of those that failed.
type Update struct {
	Type    string
	Results []Row
	Removed []Key
	Errors  []Error
	Scopes  []Scope
	// gone are the removed rows, in Removed's order, for subscribers that
	// keep only some rows.
	gone []Row
}

// MarshalJSON writes a snapshot without removed and a change with it.
func (u Update) MarshalJSON() ([]byte, error) {
	results, errs, scopes := orEmpty(u.Results), orEmpty(u.Errors), orEmpty(u.Scopes)
	if u.Type == TypeSnapshot {
		return json.Marshal(struct { //nolint:wrapcheck // encoding plain values
			Type    string  `json:"type"`
			Results []Row   `json:"results"`
			Errors  []Error `json:"errors"`
			Scopes  []Scope `json:"scopes"`
		}{u.Type, results, errs, scopes})
	}
	return json.Marshal(struct { //nolint:wrapcheck // encoding plain values
		Type    string  `json:"type"`
		Results []Row   `json:"results"`
		Removed []Key   `json:"removed"`
		Errors  []Error `json:"errors"`
		Scopes  []Scope `json:"scopes"`
	}{u.Type, results, orEmpty(u.Removed), errs, scopes})
}

// UnmarshalJSON reads either.
func (u *Update) UnmarshalJSON(data []byte) error {
	var wire struct {
		Type    string  `json:"type"`
		Results []Row   `json:"results"`
		Removed []Key   `json:"removed"`
		Errors  []Error `json:"errors"`
		Scopes  []Scope `json:"scopes"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err //nolint:wrapcheck // the caller words it
	}
	*u = Update{Type: wire.Type, Results: wire.Results, Removed: wire.Removed, Errors: wire.Errors, Scopes: wire.Scopes}
	return nil
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func (u Update) empty() bool {
	return len(u.Results) == 0 && len(u.Removed) == 0 && len(u.Scopes) == 0
}

// scopeState is a scope and its latest error.
type scopeState struct {
	scope Scope
	err   *Error
}

// Store is a daemon's current view of its boxes. Every change to it goes to
// its subscribers.
type Store struct {
	mu     sync.Mutex
	rows   map[Key]Row
	scopes map[ScopeKey]scopeState
	subs   map[*Subscriber]struct{}
}

// NewStore returns an empty store.
func NewStore() *Store {
	return &Store{rows: map[Key]Row{}, scopes: map[ScopeKey]scopeState{}, subs: map[*Subscriber]struct{}{}}
}

// SetScope sets a scope's state and error. A scope read in full gives its
// rows, which replace the scope's; nil rows keep the last known ones.
func (s *Store) SetScope(scope Scope, scopeErr *Error, rows []Row) Update {
	s.mu.Lock()
	defer s.mu.Unlock()
	change := Update{Type: TypeChange}
	key := scope.Key()
	if old, ok := s.scopes[key]; !ok || old.scope.State != scope.State || !sameError(old.err, scopeErr) {
		change.Scopes = append(change.Scopes, scope)
		if scopeErr != nil {
			change.Errors = append(change.Errors, *scopeErr)
		}
	}
	s.scopes[key] = scopeState{scope: scope, err: scopeErr}
	if rows != nil {
		seen := make(map[Key]bool, len(rows))
		for _, row := range rows {
			seen[row.Key()] = true
			if old, ok := s.rows[row.Key()]; !ok || !old.equal(row) {
				s.rows[row.Key()] = row
				change.Results = append(change.Results, row)
			}
		}
		for k, row := range s.rows {
			if k.Manager == key.Manager && k.Rootful == key.Rootful && !seen[k] {
				delete(s.rows, k)
				change.Removed = append(change.Removed, k)
				change.gone = append(change.gone, row)
			}
		}
	}
	return s.publish(change)
}

func sameError(a, b *Error) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.StatusCode == b.StatusCode && a.Detail == b.Detail
}

// SetRow adds or replaces one box's row.
func (s *Store) SetRow(row Row) Update {
	s.mu.Lock()
	defer s.mu.Unlock()
	change := Update{Type: TypeChange}
	if old, ok := s.rows[row.Key()]; !ok || !old.equal(row) {
		s.rows[row.Key()] = row
		change.Results = []Row{row}
	}
	return s.publish(change)
}

// DeleteRow removes one box's row.
func (s *Store) DeleteRow(key Key) Update {
	s.mu.Lock()
	defer s.mu.Unlock()
	change := Update{Type: TypeChange}
	if row, ok := s.rows[key]; ok {
		delete(s.rows, key)
		change.Removed, change.gone = []Key{key}, []Row{row}
	}
	return s.publish(change)
}

// Row is one box's row.
func (s *Store) Row(key Key) (Row, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.rows[key]
	return row, ok
}

func (s *Store) snapshot(keep func(Row) bool) Update {
	snap := Update{Type: TypeSnapshot, Results: s.rowsLocked(keep)}
	snap.Scopes, snap.Errors = s.scopesLocked()
	return snap
}

// Rows are the rows keep keeps, in snapshot order; nil keeps every row.
func (s *Store) Rows(keep func(Row) bool) []Row {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rowsLocked(keep)
}

// rowsLocked is Rows with the store's lock held.
func (s *Store) rowsLocked(keep func(Row) bool) []Row {
	var rows []Row
	for _, row := range s.rows {
		if keep == nil || keep(row) {
			rows = append(rows, row)
		}
	}
	slices.SortFunc(rows, compareRows)
	return rows
}

// Scopes are the scopes and their errors now.
func (s *Store) Scopes() ([]Scope, []Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scopesLocked()
}

// scopesLocked is Scopes with the store's lock held.
func (s *Store) scopesLocked() ([]Scope, []Error) {
	scopes := make([]Scope, 0, len(s.scopes))
	for _, state := range s.scopes {
		scopes = append(scopes, state.scope)
	}
	slices.SortFunc(scopes, func(a, b Scope) int {
		return cmp.Or(strings.Compare(a.Manager, b.Manager), compareBool(a.Rootful, b.Rootful))
	})
	var errs []Error
	for _, scope := range scopes {
		if err := s.scopes[scope.Key()].err; err != nil {
			errs = append(errs, *err)
		}
	}
	return scopes, errs
}

func compareRows(a, b Row) int {
	return cmp.Or(strings.Compare(a.Manager, b.Manager), compareBool(a.Rootful, b.Rootful),
		strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

// publish queues a change for every subscriber, and returns it.
func (s *Store) publish(change Update) Update {
	if change.empty() {
		return change
	}
	slices.SortFunc(change.Results, compareRows)
	for sub := range s.subs {
		if kept := change.keep(sub.keep); !kept.empty() {
			sub.push(kept)
		}
	}
	return change
}

// keep is the change with only the rows keep keeps, added, changed or
// removed; nil keeps every row.
func (u Update) keep(keep func(Row) bool) Update {
	if keep == nil {
		return u
	}
	kept := Update{Type: u.Type, Errors: u.Errors, Scopes: u.Scopes}
	for _, row := range u.Results {
		if keep(row) {
			kept.Results = append(kept.Results, row)
		}
	}
	for i, row := range u.gone {
		if keep(row) {
			kept.Removed = append(kept.Removed, u.Removed[i])
		}
	}
	return kept
}

// Subscribe returns a subscriber whose first update is a snapshot. It
// receives only the rows keep keeps; nil keeps every row.
func (s *Store) Subscribe(keep func(Row) bool) *Subscriber {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := &Subscriber{store: s, keep: keep, wake: make(chan struct{}, 1), behind: true}
	s.subs[sub] = struct{}{}
	sub.signal()
	return sub
}

// Subscriber receives a store's updates in order, or a snapshot in place of
// those it fell too far behind on.
type Subscriber struct {
	store *Store
	keep  func(Row) bool
	wake  chan struct{}
	// queue and behind are guarded by the store's lock; behind means the
	// next update is a snapshot.
	queue  []Update
	behind bool
}

func (sub *Subscriber) push(change Update) {
	if !sub.behind {
		if len(sub.queue) == queueSize {
			sub.queue, sub.behind = nil, true
		} else {
			sub.queue = append(sub.queue, change)
		}
	}
	sub.signal()
}

func (sub *Subscriber) signal() {
	select {
	case sub.wake <- struct{}{}:
	default:
	}
}

// Next waits for the subscriber's next update.
func (sub *Subscriber) Next(ctx context.Context) (Update, error) {
	for {
		sub.store.mu.Lock()
		switch {
		case sub.behind:
			sub.behind = false
			snap := sub.store.snapshot(sub.keep)
			sub.store.mu.Unlock()
			return snap, nil
		case len(sub.queue) > 0:
			next := sub.queue[0]
			sub.queue = sub.queue[1:]
			sub.store.mu.Unlock()
			return next, nil
		}
		sub.store.mu.Unlock()
		select {
		case <-ctx.Done():
			return Update{}, ctx.Err() //nolint:wrapcheck // the caller's own cancellation
		case <-sub.wake:
		}
	}
}

// Close stops the subscriber's updates.
func (sub *Subscriber) Close() {
	sub.store.mu.Lock()
	defer sub.store.mu.Unlock()
	delete(sub.store.subs, sub)
}
