package pool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// The reasons a pod's record gives for its end.
const (
	WhyReleased     = "released"      // its holder gave it back for removal, or a dev pod's holder gave it back
	WhyDropped      = "dropped"       // a dev pod removed by its name
	WhyIdle         = "idle"          // idle past the pool's backstop, or it removed itself after its idle time
	WhyCap          = "cap"           // a dev pod at its age limit
	WhyUnclaimed    = "unclaimed"     // a pod granted that nobody read, or a dev pod ready and never taken
	WhyLapsed       = "lease lapsed"  // a dev lease not confirmed in time
	WhyNotPrepared  = "not prepared"  // its lease marker could not be written
	WhyRentalFailed = "rental failed" // no provider could rent it
	WhyGone         = "gone"          // it vanished from its provider and nobody knows why
)

// RecordVersion is the version of Record.
const RecordVersion = 1

// textMax is the longest error or origin text a record keeps.
const textMax = 120

// Try is one failed try at renting a pod, kept with it.
type Try struct {
	Provider string    `json:"provider"`
	At       time.Time `json:"at"`
	Error    string    `json:"error"`
}

// Record is a pod's whole life, written once when it has gone (or its rental failed): a hand-over to whatever keeps the
// records. It holds no address, key or lease id. Report is the pod's last report, added by the keeper, never the pool.
type Record struct {
	V            int             `json:"v"`
	Pod          string          `json:"pod"`
	Kind         string          `json:"kind"` // "session" for a dev pod, "review" for any other
	CPU          bool            `json:"cpu"`
	Provider     string          `json:"provider"`
	PricePerHour float64         `json:"price_per_hour"`
	Asked        *time.Time      `json:"asked,omitempty"`
	Ready        *time.Time      `json:"ready,omitempty"`
	Ended        time.Time       `json:"ended"`
	Why          string          `json:"why"`
	RentUSD      float64         `json:"rent_usd"`
	Adopted      bool            `json:"adopted"`
	Tries        []Try           `json:"tries,omitempty"`
	Uses         []RecordUse     `json:"uses,omitempty"`
	Report       json.RawMessage `json:"report,omitempty"`
}

// RecordUse is one lease on the pod.
type RecordUse struct {
	Plan     string     `json:"plan"`
	Branch   string     `json:"branch"`
	Run      string     `json:"run"`
	Origin   Origin     `json:"origin"`
	Granted  time.Time  `json:"granted"`
	Released *time.Time `json:"released,omitempty"`
	CostUSD  float64    `json:"cost_usd"`
	Trial    bool       `json:"trial"`
	Ran      *Ran       `json:"ran,omitempty"`
}

// FileName is the record's file in the folder, and the end of its key in the bucket: the end time, then the pod.
func (r Record) FileName() string {
	return r.Ended.UTC().Format("20060102-150405") + "-" + r.Pod + ".json"
}

// oneLine is s on one line, cut to max characters.
func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max])
	}
	return s
}

func at(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC()
	return &t
}

// hours is d in hours, never below 0: a pod's last listing may come before the lease that ended with it.
func hours(d time.Duration) float64 { return max(0, d).Hours() }

// useCost is a settled lease's whole cost: its own time and the idle time it left.
func useCost(l *lease) float64 {
	return round(l.Price*hours(l.Released.Sub(l.Granted)) + l.IdleCost)
}

// normalOrigin is an origin as it is kept: "by" is one of the three or "unknown", the texts one line.
func normalOrigin(o *Origin) Origin {
	if o == nil {
		return Origin{By: OriginUnknown}
	}
	out := Origin{By: o.By, Machine: oneLine(o.Machine, textMax), For: oneLine(o.For, textMax)}
	switch o.By {
	case OriginSession, OriginDaemon, OriginSchedule:
	default:
		out.By = OriginUnknown
	}
	return out
}

// recordOf is the record of a pod that ended at end for that reason; its leases are settled.
func recordOf(pd *pod, why string, end time.Time) Record {
	kind := "review"
	if pd.dev() {
		kind = "session"
	}
	r := Record{V: RecordVersion, Pod: pd.Name, Kind: kind, CPU: pd.CPU, Provider: pd.Provider, PricePerHour: pd.Machine.PricePerHour,
		Asked: at(pd.Started), Ready: at(pd.Ready), Ended: end.UTC(), Why: why, Adopted: pd.Found, Tries: pd.Tries}
	if pd.Machine.PricePerHour > 0 {
		r.RentUSD = round(pd.Machine.PricePerHour * hours(end.Sub(pd.Started)))
	}
	for i := range pd.Uses {
		l := &pd.Uses[i]
		r.Uses = append(r.Uses, RecordUse{Plan: l.Plan, Branch: l.Branch, Run: l.Run, Origin: normalOrigin(l.Origin), Granted: l.Granted.UTC(),
			Released: at(l.Released), CostUSD: useCost(l), Trial: l.Trial, Ran: l.Ran})
	}
	return r
}

// saveRecord hands a record to the folder, in the background and by rename, so a slow or broken disk never holds up a
// removal and the reader never sees half a file. A record that cannot be written is logged and lost. Without a folder
// nothing is written.
func (p *Pool) saveRecord(r Record) {
	if p.records == "" {
		return
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		if err := writeRecord(p.records, r); err != nil {
			p.log.Error("cannot write a pod's record", "pod", r.Pod, "err", err)
		}
	}()
}

func writeRecord(dir string, r Record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".record-*.tmp")
	if err != nil {
		return err
	}
	_, err = tmp.Write(append(data, '\n'))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(dir, r.FileName()))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// goneWhyLocked is why a pod that vanished from its provider is said to have ended: "idle" only when it had no lease and
// had been idle for the idle time (its own watchdog removes it then), otherwise nobody knows.
func (p *Pool) goneWhyLocked(pd *pod, now time.Time) string {
	idle := time.Duration(p.cfg.IdleMinutes) * time.Minute
	if !pd.dev() && pd.Lease == "" && !pd.IdleSince.IsZero() && now.Sub(pd.IdleSince) >= idle {
		return WhyIdle
	}
	return WhyGone
}

// tryCollector gathers the failed tries of one rental, which runs outside the pool's lock.
type tryCollector struct {
	mu    sync.Mutex
	now   func() time.Time
	tries []Try
}

type tryKey struct{}

func (c *tryCollector) note(provider string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tries = append(c.tries, Try{Provider: provider, At: c.now().UTC(), Error: oneLine(err.Error(), textMax)})
}

// NoteTry is for a provider that tries more than once inside one Rent (another card, another offer): it tells the pool
// each try that failed and was not the one it returns, so the pod's record holds it also when a later try succeeds.
// Outside a rental it does nothing.
func NoteTry(ctx context.Context, provider string, err error) {
	if c, _ := ctx.Value(tryKey{}).(*tryCollector); c != nil && err != nil {
		c.note(provider, err)
	}
}
