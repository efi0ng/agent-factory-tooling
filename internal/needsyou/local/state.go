package local

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
)

// The delivery phases of an answer the program types: intent is written before the typing, so a run that stops in
// between is known to the next one and never types again.
const (
	PhaseTyping = "typing"
	PhaseTyped  = "typed"
)

// Delivery is an answer this program typed (or meant to type) into a session. It is kept after the answer is
// confirmed, so the session's record of the typed prompt is known as ours and clears only the answered question.
type Delivery struct {
	ID       string    `json:"id"`
	AnswerAt time.Time `json:"answer_at"` // the service's time for the answer: the same text answered again later is a new answer
	Terminal string    `json:"terminal"`
	Session  string    `json:"session"`
	Title    string    `json:"title"`
	Text     string    `json:"text"`
	Phase    string    `json:"phase"`
	IntentAt time.Time `json:"intent_at"`
	TypedAt  time.Time `json:"typed_at,omitzero"`
	Done     bool      `json:"done,omitempty"` // confirmed to the service
}

// Deliveries is answers.json. Only the delivery phase writes it, under deliver.lock.
type Deliveries struct {
	Entries []Delivery `json:"entries"`
}

// Listed is list.json: what the list phase kept for the next run. Only the list phase writes it, under sync.lock.
type Listed struct {
	Signature string              `json:"signature"` // of the last list the service accepted
	SentAt    time.Time           `json:"sent_at"`
	Questions []needsyou.Question `json:"questions"` // the last list worked out, to keep a session whose record cannot be read
	PRs       PRCache             `json:"prs"`
	Merged    Merged              `json:"merged"` // the last merged list, for when the service cannot be reached
}

// PRCache is the PR lines read from GitHub and when.
type PRCache struct {
	At    time.Time           `json:"at"`
	Lines []needsyou.Question `json:"lines"`
}

// Store is the state folder.
type Store struct{ Dir string }

func (s Store) path(name string) string { return filepath.Join(s.Dir, name) }

func (s Store) load(name string, into any) error {
	data, err := os.ReadFile(s.path(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, into)
}

// save replaces the file whole, so a reader (the other phase) never sees half of it.
func (s Store) save(name string, v any) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.Dir, name+".*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), s.path(name))
}

func (s Store) Deliveries() (d Deliveries, err error) { return d, s.load("answers.json", &d) }
func (s Store) SaveDeliveries(d Deliveries) error     { return s.save("answers.json", d) }
func (s Store) Listed() (l Listed, err error)         { return l, s.load("list.json", &l) }
func (s Store) SaveListed(l Listed) error             { return s.save("list.json", l) }
