// Package needsyou is the service that keeps what waits on the owner: each source (one of the owner's computers, or a
// pod) sends its whole list of open questions, the owner reads the merged list and answers, and a source collects its
// answers and confirms each delivery. It is the only writer of its JetStream bucket; callers reach it by subject.
//
// Who a request is from is never in its body: a source is named by the subject, and the broker's login rights decide
// which subjects a login may publish. A pod's token lets it publish needsyou.pod.<its id>.* only; the owner's login
// publishes needsyou.pc.<computer>.* (the owner's computers share one login and each sends under its own name),
// needsyou.list and needsyou.answer.
package needsyou

import "time"

// ProtocolVersion is the version every request carries and every reply names. A request of another version is refused.
const ProtocolVersion = 2

// Bucket is the key-value bucket the service owns.
const Bucket = "needsyou"

// A source's kinds. A source is named <kind>.<name>, e.g. pc.laptop or pod.run-12.
const (
	KindPC  = "pc"
	KindPod = "pod"
)

// The operations a source calls, as the last subject token: needsyou.<kind>.<name>.<op>.
const (
	OpPut     = "put"     // replace the source's whole open list
	OpCollect = "collect" // read the source's answers not yet confirmed
	OpConfirm = "confirm" // say whether one answer was delivered
)

// The owner's own subjects.
const (
	SubjectList   = "needsyou.list"   // the merged list
	SubjectAnswer = "needsyou.answer" // answer one question
)

// Subject patterns, as the service subscribes and the broker exports them.
const (
	PatternPC  = "needsyou.pc.*.*"
	PatternPod = "needsyou.pod.*.*"
)

// OwnerServices are what the owner's login may call; PodServices what a pod's job token may, each on its own id only.
var (
	OwnerServices = []string{PatternPC, SubjectList, SubjectAnswer}
	PodServices   = []string{PatternPod}
	Services      = append(append([]string{}, OwnerServices...), PodServices...)
)

// Subject is the subject of an operation of source name of kind.
func Subject(kind, name, op string) string { return "needsyou." + kind + "." + name + "." + op }

// A question's groups, kinds and the answer's states.
const (
	GroupNow      = "now"
	GroupLater    = "later"
	GroupWhenever = "whenever"

	QuestionKind = "question"
	KindGoToTab  = "go-to-tab"
	KindPR       = "pr"

	StatePending = "pending" // typed in nowhere yet: waiting for the source to collect and confirm
	StateFailed  = "failed"  // the source said it could not deliver it; the text is kept
)

// Option is one suggested answer: `1. **Drop them (recommended):** the tab removes both rules.`
type Option struct {
	Label       string `json:"label"`
	Detail      string `json:"detail,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

// Question is one thing that waits on the owner. A source sends everything but Key and Rev, which the service sets: Key
// names the question (its session and AgentKey), Rev changes when what the owner would be answering changes, the title
// included. AgentKey is the question's name for the agent and the owner: the one an agent writes as `**Key:**` and settles
// by, so a reworded title is still the same question.
type Question struct {
	Session  string    `json:"session"` // the harness session that asked
	AgentKey string    `json:"agent_key"`
	Title    string    `json:"title"`
	Issue    string    `json:"issue,omitempty"`
	Why      string    `json:"why,omitempty"`
	Options  []Option  `json:"options,omitempty"`
	Group    string    `json:"group"` // now, later or whenever
	AskedAt  time.Time `json:"asked_at"`
	Where    string    `json:"where,omitempty"` // where to go: a terminal, a tab or a link
	Kind     string    `json:"kind"`            // question, go-to-tab or pr
	Asked    bool      `json:"asked,omitempty"` // an agent's own question, so the owner may dismiss it even when it only goes to its tab
	Key      string    `json:"key,omitempty"`
	Rev      string    `json:"rev,omitempty"`
}

// Answer is the owner's answer to one question, kept until its source confirms the delivery.
type Answer struct {
	ID       string    `json:"id"`
	Source   string    `json:"source"`
	Key      string    `json:"key"`
	Session  string    `json:"session"`
	AgentKey string    `json:"agent_key"` // the question's, so a late answer is never taken for another question's
	Title    string    `json:"title"`     // for showing an answer whose question is gone
	Rev      string    `json:"rev"`
	Text     string    `json:"text"`
	Dismiss  bool      `json:"dismiss,omitempty"` // clears the question without typing anything
	At       time.Time `json:"at"`
	State    string    `json:"state"`
	FailedAt time.Time `json:"failed_at,omitzero"`
	Reason   string    `json:"reason,omitempty"`
}

// QuestionView is a question as the owner's list shows it, with its answer when there is one.
type QuestionView struct {
	Question
	Answer *Answer `json:"answer,omitempty"`
}

// SourceView is one source in the merged list. OutOfReach is set when the source has not been heard from for the
// configured time: its questions stay listed. Lost holds answers that could not be delivered and whose question is gone.
type SourceView struct {
	Source     string         `json:"source"`
	LastSeen   time.Time      `json:"last_seen"`
	OutOfReach bool           `json:"out_of_reach,omitempty"`
	Questions  []QuestionView `json:"questions"`
	Lost       []Answer       `json:"lost,omitempty"`
}

// PutIn replaces the source's whole open list.
type PutIn struct {
	V         int        `json:"v"`
	Questions []Question `json:"questions"`
}

// CollectIn asks for the source's answers that are not confirmed.
type CollectIn struct {
	V int `json:"v"`
}

// ConfirmIn says one answer was delivered, or (Delivered false) could not be, with the reason.
type ConfirmIn struct {
	V         int    `json:"v"`
	ID        string `json:"id"`
	Delivered bool   `json:"delivered"`
	Reason    string `json:"reason,omitempty"`
}

// ListIn asks for the merged list.
type ListIn struct {
	V int `json:"v"`
}

// AnswerIn answers one question of Source, naming it by its session, its AgentKey and its Rev as the list showed them.
// Dismiss (with no Text) clears the question without typing anything into the session.
type AnswerIn struct {
	V        int    `json:"v"`
	Source   string `json:"source"`
	Session  string `json:"session"`
	AgentKey string `json:"agent_key"`
	Rev      string `json:"rev"`
	Text     string `json:"text,omitempty"`
	Dismiss  bool   `json:"dismiss,omitempty"`
}

// Reply answers every call. Put returns Cut: how many questions had their text cut. Collect returns Answers, list
// Sources, answer the Answer; Duplicate marks an answer already waiting for delivery, returned as it is.
type Reply struct {
	V         int          `json:"v"`
	OK        bool         `json:"ok"`
	Error     string       `json:"error,omitempty"`
	Cut       int          `json:"cut,omitempty"`
	Sources   []SourceView `json:"sources,omitempty"`
	Answers   []Answer     `json:"answers,omitempty"`
	Answer    *Answer      `json:"answer,omitempty"`
	Duplicate bool         `json:"duplicate,omitempty"`
}
