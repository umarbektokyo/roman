// Package social is the sharing side of the app: accounts, posts, likes and
// remixes. A post is a recipe (dataset, region, params) plus the image the
// server rendered from it, so people never upload pictures: there is nothing
// to moderate but short text.
package social

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// User is an account. Hash is PBKDF2-SHA256 of the password.
type User struct {
	ID        string    `json:"id"`
	Handle    string    `json:"handle"`
	Salt      []byte    `json:"salt"`
	Hash      []byte    `json:"hash"`
	Iter      int       `json:"iter"`
	Gen       int       `json:"gen"` // bumped on password change: old sessions stop working
	Created   time.Time `json:"created"`
	Name      string    `json:"name,omitempty"` // display name
	Bio       string    `json:"bio,omitempty"`
	Following []string  `json:"following,omitempty"` // user IDs
	SeenAt    time.Time `json:"seenAt,omitempty"`    // activity read up to here
	// Consent and recovery (see docs/PRODUCT.md, "What is stored")
	TermsAt  time.Time `json:"termsAt,omitempty"`  // accepted the terms and confirmed 16+
	TermsV   string    `json:"termsV,omitempty"`   // which terms version
	Recovery []string  `json:"recovery,omitempty"` // SHA-256 of unused recovery codes
	DeleteAt time.Time `json:"deleteAt,omitempty"` // account removal is due then; logging in cancels
}

// Post is one shared image.
type Post struct {
	ID           string          `json:"id"`
	UserID       string          `json:"user"`
	Title        string          `json:"title"`
	Dataset      string          `json:"dataset"`
	DatasetTitle string          `json:"datasetTitle"`
	Region       string          `json:"region"`
	RegionName   string          `json:"regionName"`
	Credit       string          `json:"credit"`
	Label        string          `json:"label"` // non-empty for synthetic or simulated data
	Params       json.RawMessage `json:"params"`
	W            int             `json:"w"` // size of the stored image
	H            int             `json:"h"`
	Created      time.Time       `json:"created"`
	Likes        []string        `json:"likes"` // user IDs
	RemixOf      string          `json:"remixOf,omitempty"`
	Deleted      bool            `json:"deleted,omitempty"`
	Gone         string          `json:"gone,omitempty"` // why it is hidden: "account" (pending deletion) or "moderator"
	Why          string          `json:"why,omitempty"`  // moderator's reason, shown to the author
}

type db struct {
	Users    []*User    `json:"users"`
	Posts    []*Post    `json:"posts"`
	Comments []*Comment `json:"comments"`
	Events   []*Event   `json:"events"`
	Reports  []*Report  `json:"reports"`
}

// store keeps everything in memory and writes the whole file on each change.
// Fine for thousands of posts; the images live next to it as files.
type store struct {
	mu   sync.RWMutex
	path string
	db   db
}

func openStore(dir string) (*store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "img"), 0o755); err != nil {
		return nil, err
	}
	s := &store{path: filepath.Join(dir, "social.json")}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.db); err != nil {
		return nil, err
	}
	return s, nil
}

// saveLocked writes the file atomically. Callers hold mu for writing.
func (s *store) saveLocked() error {
	b, err := json.Marshal(s.db)
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *store) userByHandle(h string) *User {
	for _, u := range s.db.Users {
		if u.Handle == h {
			return u
		}
	}
	return nil
}

func (s *store) userByID(id string) *User {
	for _, u := range s.db.Users {
		if u.ID == id {
			return u
		}
	}
	return nil
}

func (s *store) post(id string) *Post {
	for _, p := range s.db.Posts {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// newID is 12 lowercase base32 characters (60 random bits).
func newID() string {
	const abc = "abcdefghijkmnpqrstuvwxyz23456789"
	b := make([]byte, 12)
	rand.Read(b)
	for i := range b {
		b[i] = abc[int(b[i])%len(abc)]
	}
	return string(b)
}
