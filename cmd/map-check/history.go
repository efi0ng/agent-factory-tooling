package main

import (
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Review is the newest commit whose message has a `Card-reviewed:` line for a card: every claim of the card was
// checked against the code at that commit.
type Review struct {
	Commit string    `json:"commit"`
	Date   time.Time `json:"date"`
}

type commit struct {
	hash    string
	date    time.Time
	message string
}

// commitLog is `git log` over args, newest first. An unreadable history is an error.
func commitLog(root string, args ...string) ([]commit, error) {
	full := append([]string{"-C", root, "log", "--format=%x1e%H%x1f%cI%x1f%B"}, args...)
	out, err := exec.Command("git", full...).Output()
	if err != nil {
		return nil, fmt.Errorf("git log %s failed: %w", strings.Join(args, " "), err)
	}
	commits := []commit{}
	for _, record := range strings.Split(string(out), "\x1e")[1:] {
		fields := strings.SplitN(record, "\x1f", 3)
		date, err := time.Parse(time.RFC3339, fields[1])
		if err != nil {
			return nil, err
		}
		commits = append(commits, commit{fields[0], date, fields[2]})
	}
	return commits, nil
}

// trailerLines are the values of a commit message's `<key>: <value>` lines, whatever the value (empty, or several
// words). The message rules read these; the tool's own readers read trailerValues.
func trailerLines(message, key string) []string {
	re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:[ \t]*(\S.*?)?[ \t]*\r?$`)
	return findAll(re, message)
}

// trailerValues are the values of a commit message's `<key>: <value>` lines that have one word. A line with
// several words is prose that wrapped to start with the key, and is skipped.
func trailerValues(message, key string) []string {
	re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:[ \t]*(\S.*?)[ \t]*\r?$`)
	values := []string{}
	for _, value := range findAll(re, message) {
		if len(strings.Fields(value)) == 1 {
			values = append(values, value)
		}
	}
	return values
}

// cardName is the file name of a `docs/map/<card>.md` value, ok false for any other value.
func cardName(value string) (string, bool) {
	name, found := strings.CutPrefix(value, mapDir+"/")
	return name, found && !strings.Contains(name, "/") && strings.HasSuffix(name, ".md")
}

// reviews maps each card name to the newest `Card-reviewed:` commit in HEAD's history. A line for a file that is
// no card is kept here and ignored by whoever looks cards up.
func reviews(root string) (map[string]Review, error) {
	log, err := commitLog(root, "HEAD")
	if err != nil {
		return nil, err
	}
	found := map[string]Review{}
	for _, c := range log {
		for _, value := range trailerValues(c.message, "Card-reviewed") {
			if name, ok := cardName(value); ok && c.date.After(found[name].Date) {
				found[name] = Review{c.hash, c.date}
			}
		}
	}
	return found, nil
}

// addedDates maps each map file name to the date of the commit that added it (the earliest, when it was added
// more than once).
func addedDates(root string) (map[string]time.Time, error) {
	out, err := exec.Command("git", "-C", root, "log", "--diff-filter=A", "--no-renames", "--name-only",
		"--format=%x1e%cI", "HEAD", "--", mapDir).Output()
	if err != nil {
		return nil, fmt.Errorf("git log failed: %w", err)
	}
	added := map[string]time.Time{}
	for _, record := range strings.Split(string(out), "\x1e")[1:] {
		lines := strings.Fields(record)
		date, err := time.Parse(time.RFC3339, lines[0])
		if err != nil {
			return nil, err
		}
		for _, file := range lines[1:] {
			if name, ok := cardName(file); ok {
				if had, seen := added[name]; !seen || date.Before(had) {
					added[name] = date
				}
			}
		}
	}
	return added, nil
}

// withReviews sets each card's Reviewed from HEAD's history.
func withReviews(root string, cards []Card) error {
	found, err := reviews(root)
	if err != nil {
		return err
	}
	for i := range cards {
		if review, ok := found[cards[i].Name]; ok {
			cards[i].Reviewed = &review
		}
	}
	return nil
}

// QueueEntry is one card of the audit order.
type QueueEntry struct {
	Name     string     `json:"name"`
	Added    *time.Time `json:"added"` // nil when no commit in HEAD's history added it
	Reviewed *Review    `json:"reviewed"`
}

// auditQueue orders the cards for a full review: never reviewed first, by the date added, then by the date of
// the newest review; oldest first, the name as tie-break. An edit of a card never moves it.
func auditQueue(root string) ([]QueueEntry, error) {
	cards, err := loadCards(root)
	if err != nil {
		return nil, err
	}
	if err := withReviews(root, cards); err != nil {
		return nil, err
	}
	added, err := addedDates(root)
	if err != nil {
		return nil, err
	}
	queue := make([]QueueEntry, len(cards))
	for i, card := range cards {
		queue[i] = QueueEntry{Name: card.Name, Reviewed: card.Reviewed}
		if date, ok := added[card.Name]; ok {
			queue[i].Added = &date
		}
	}
	sort.SliceStable(queue, func(i, j int) bool { return queueBefore(queue[i], queue[j]) })
	return queue, nil
}

// key is the date a card is ordered by: never-reviewed cards (group 0) by when added, the rest (group 1) by
// their newest review. A card no commit added (uncommitted) goes last of its group.
func (e QueueEntry) key() (int, time.Time) {
	if e.Reviewed != nil {
		return 1, e.Reviewed.Date
	}
	if e.Added == nil {
		return 0, time.Unix(1<<40, 0)
	}
	return 0, *e.Added
}

func queueBefore(a, b QueueEntry) bool {
	groupA, dateA := a.key()
	groupB, dateB := b.key()
	if groupA != groupB {
		return groupA < groupB
	}
	if !dateA.Equal(dateB) {
		return dateA.Before(dateB)
	}
	return a.Name < b.Name
}
