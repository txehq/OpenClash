// Package officelog is the 90-day log: who, by whom, when, what and with which result.
// Nothing else goes in: no link, password, rule, address or error text.
package officelog

import (
	"bytes"
	"encoding/json"
	"os"
	"sync"
	"time"

	"github.com/txehq/OpenClash/office/internal/store"
)

// Keep is how long an entry stays.
const Keep = 90 * 24 * time.Hour

type Entry struct {
	Time   time.Time `json:"time"`
	Who    string    `json:"who,omitempty"`    // the engineer's name; empty for a shared setting
	WhoID  string    `json:"who_id,omitempty"` // and permanent id
	By     string    `json:"by"`
	Action string    `json:"action"`
	Result string    `json:"result"` // done, failed, blocked, or waiting for a person
	Key    string    `json:"key,omitempty"`
}

type Log struct {
	mu   sync.Mutex
	path string
	now  func() time.Time
	Hook func(string)
}

func Open(path string, now func() time.Time) *Log {
	return &Log{path: path, now: now, Hook: func(string) {}}
}

// Append adds an entry. An entry whose Key is already there is skipped: after a crash the
// daemon cannot know whether it was written.
func (l *Log) Append(e Entry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	entries, err := l.read()
	if err != nil {
		return err
	}
	for _, o := range entries {
		if e.Key != "" && o.Key == e.Key {
			return nil
		}
	}
	e.Time = l.now().UTC().Truncate(time.Second)
	return l.write(append(entries, e))
}

// List returns the entries of the last 90 days, newest first.
func (l *Log) List() ([]Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entries, err := l.read()
	out := make([]Entry, 0, len(entries))
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		e.Key = ""
		out = append(out, e)
	}
	return out, err
}

// Prune removes entries older than 90 days from the file.
func (l *Log) Prune() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, err := os.ReadFile(l.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	entries, err := l.read()
	if err != nil || len(entries) == bytes.Count(b, []byte("\n")) {
		return err
	}
	return l.write(entries)
}

// read returns the entries that are young enough. A line that cannot be read is dropped.
func (l *Log) read() ([]Entry, error) {
	b, err := os.ReadFile(l.path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	oldest := l.now().Add(-Keep)
	var out []Entry
	for _, line := range bytes.Split(b, []byte("\n")) {
		var e Entry
		if len(line) > 0 && json.Unmarshal(line, &e) == nil && e.Time.After(oldest) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (l *Log) write(entries []Entry) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, e := range entries {
		if err := enc.Encode(e); err != nil {
			return err
		}
	}
	return store.WriteFile(l.path, b.Bytes(), l.Hook)
}
