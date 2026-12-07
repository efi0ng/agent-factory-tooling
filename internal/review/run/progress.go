package run

import (
	"encoding/json"
	"io"
	"math"
	"os"
	"sync"
	"time"
)

// Stages a heartbeat names.
const (
	stageWaiting   = "waiting"
	stageSetup     = "setup"
	stageInstall   = "install"
	stageModel     = "model"
	stageTests     = "tests"
	stageTriage    = "triage"
	stageAfter     = "after"
	stageReleasing = "releasing"
	stageEnded     = "ended"
)

// beatFile is the heartbeat's JSON. It never holds the lease id, the pod's address or a key.
type beatFile struct {
	Time         time.Time `json:"time"`
	Run          string    `json:"run"`
	Plan         string    `json:"plan"`
	Head         string    `json:"head"`
	Stage        string    `json:"stage"`
	StageSince   time.Time `json:"stage_since"`
	LastActivity time.Time `json:"last_activity"`
	Pod          *beatPod  `json:"pod,omitempty"`
	PodUSD       float64   `json:"pod_usd_so_far"`
	ModelUSD     float64   `json:"model_usd_so_far"`
	Outcome      string    `json:"outcome,omitempty"`
}

type beatPod struct {
	Name         string  `json:"name"`
	PricePerHour float64 `json:"price_per_hour"`
}

// progress is what the run is doing now: its stage and when its pod last showed activity. The inactivity stop reads it,
// and, with a path, it is written to the heartbeat file once a minute and at each stage change.
type progress struct {
	path  string
	clock Clock
	say   func(string)
	spent func() float64 // the model's spend so far

	mu      sync.Mutex
	st      beatFile
	granted time.Time
	until   time.Time // when the pod stopped counting: the last beat
	warned  bool
}

func newProgress(path string, d Deps, say func(string), j Job, runID string, spent func() float64) *progress {
	now := d.Clock.Now()
	return &progress{path: path, clock: d.Clock, say: say, spent: spent,
		st: beatFile{Run: runID, Plan: j.Plan, Head: j.Head, Stage: stageWaiting, StageSince: now, LastActivity: now}}
}

// enter starts a stage: that is activity too.
func (p *progress) enter(stage string) {
	p.mu.Lock()
	now := p.clock.Now()
	p.st.Stage, p.st.StageSince, p.st.LastActivity = stage, now, now
	p.writeLocked()
	p.mu.Unlock()
}

// touch notes output from the stage's command.
func (p *progress) touch() {
	p.mu.Lock()
	p.st.LastActivity = p.clock.Now()
	p.mu.Unlock()
}

// leased notes the pod the run holds.
func (p *progress) leased(name string, pricePerHour float64) {
	p.mu.Lock()
	p.granted = p.clock.Now()
	p.st.Pod = &beatPod{Name: name, PricePerHour: pricePerHour}
	p.mu.Unlock()
}

// last is the current stage and the moment of its last activity.
func (p *progress) last() (string, time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.st.Stage, p.st.LastActivity
}

// end writes the last beat.
func (p *progress) end(outcome string) {
	p.mu.Lock()
	p.until = p.clock.Now()
	p.st.Stage, p.st.StageSince, p.st.Outcome = stageEnded, p.until, outcome
	p.writeLocked()
	p.mu.Unlock()
}

// beat writes the file once a minute until stop is closed (enter writes it at each stage change). Without a path it does
// nothing.
func (p *progress) beat(stop <-chan struct{}) {
	if p.path == "" {
		return
	}
	for {
		select {
		case <-stop:
			return
		case <-p.clock.After(time.Minute):
			p.mu.Lock()
			p.writeLocked()
			p.mu.Unlock()
		}
	}
}

func (p *progress) writeLocked() {
	if p.path == "" {
		return
	}
	now := p.clock.Now()
	f := p.st
	f.Time = now
	if f.Pod != nil {
		held := now
		if !p.until.IsZero() {
			held = p.until
		}
		f.PodUSD = math.Round(f.Pod.PricePerHour*held.Sub(p.granted).Hours()*1e6) / 1e6
	}
	f.ModelUSD = p.spent()
	data, err := json.MarshalIndent(f, "", "  ")
	if err == nil {
		err = replaceFile(p.path, data)
	}
	if err != nil && !p.warned {
		p.warned = true
		p.say("review: the heartbeat file cannot be written (" + err.Error() + "); the run goes on without it")
	}
}

// replaceFile puts data at path through a temporary file of the same folder, so a reader never sees half a file. A
// rename onto a file a reader holds open fails on Windows for a moment: a few tries.
func replaceFile(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	var err error
	for try := 0; try < 5; try++ {
		if err = os.Rename(tmp, path); err == nil {
			return nil
		}
		time.Sleep(time.Duration(try+1) * 20 * time.Millisecond)
	}
	_ = os.Remove(tmp)
	return err
}

// touchWriter notes every write as activity.
type touchWriter struct {
	w io.Writer
	p *progress
}

func (t touchWriter) Write(b []byte) (int, error) {
	if len(b) > 0 {
		t.p.touch()
	}
	return t.w.Write(b)
}
