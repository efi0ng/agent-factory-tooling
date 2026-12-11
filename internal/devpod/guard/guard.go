// Package guard is what a dev pod holds beside the pool's watchdog: the idle guard, which clears the pod's lease marker
// when the session has gone idle with nothing unpushed and reports the pod's state, the look at unpushed work that the
// guard, `drop` and `list` all run, and the script that builds the report. All are POSIX shell scripts (the report's JSON
// is made by jq), so a container with no systemd and no ps runs them.
package guard

import (
	_ "embed"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/podssh"
	"github.com/efi0ng/agent-factory-tooling/internal/watchdog"
)

// Where the scripts live on the pod: with the watchdog and its marker.
const (
	Dir        = watchdog.Dir
	GuardPath  = Dir + "/dev-guard.sh"
	LookPath   = Dir + "/look.sh"
	ReportPath = Dir + "/report.sh"
	LogPath    = Dir + "/guard.log"
	MarkerPath = Dir + "/lease"
	// ReportDir is root's alone (mode 700): the job token is in it, and what the guard keeps for its reports.
	ReportDir = Dir + "/dev-report"
	JobFile   = ReportDir + "/job"
)

//go:embed guard.sh
var guardScript string

//go:embed look.sh
var lookScript string

//go:embed report.sh
var reportScript string

// lookName is the look's name on its command line, by which the guard knows it and its children.
const lookName = "dev-pod-unpushed-look"

// GuardScript is the guard, with the switch to the work user and the look's name in place.
func GuardScript() string {
	return strings.NewReplacer("__AS_WORK__", podssh.AsUser("$WORK_USER", `"$@"`), "__LOOK_NAME__", lookName).Replace(guardScript)
}

// LookScript is the look at unpushed work.
func LookScript() string { return lookScript }

// ReportScript builds the guard's report.
func ReportScript() string { return reportScript }

// Settings are the project's: how long idle, whose programs count, which repositories the look reads and which program
// names are no work.
type Settings struct {
	Idle     time.Duration
	WorkUser string
	Repos    []string
	Ignore   []string
	// IgnoreChildren are those of Ignore whose finished children are no work either.
	IgnoreChildren []string
	// Cistore is cistore's path on the pod, "" for a pod that does not report; Status is the project's status command.
	Cistore, Status string
	// NeedsYou, when set (it needs Cistore), runs the pod's `needs-you sync`.
	NeedsYou *NeedsYou
}

// NeedsYou is what the guard needs to run the pod's `needs-you sync` and to keep a pod with an unanswered question.
type NeedsYou struct {
	Binary, File         string
	Every, Timeout, Keep time.Duration
}

// InstallCommand starts the installed guard, detached.
func (s Settings) InstallCommand() string {
	ignore, children := s.Ignore, s.IgnoreChildren
	needs := ""
	if n := s.NeedsYou; n != nil && s.Cistore != "" {
		// Its own program, and what it runs to read the sessions and type, are no work, whatever the project's list says.
		name := path.Base(n.Binary)
		ignore, children = append(slices.Clone(ignore), name), append(slices.Clone(children), name)
		needs = fmt.Sprintf(" NEEDS_CMD=%s NEEDS_EVERY=%d NEEDS_S=%d NEEDS_KEEP_S=%d", podssh.Quote(n.Binary+" sync --bus-stdio --config "+n.File),
			int(n.Every.Seconds()), int(n.Timeout.Seconds()), int(n.Keep.Seconds()))
	}
	env := fmt.Sprintf("IDLE_S=%d WORK_USER=%s REPOS=%s IGNORE=%s IGNORE_CHILDREN=%s CISTORE=%s STATUS=%s%s", int(s.Idle.Seconds()), podssh.Quote(s.WorkUser),
		podssh.Quote(strings.Join(s.Repos, " ")), podssh.Quote(strings.Join(ignore, " ")), podssh.Quote(strings.Join(children, " ")),
		podssh.Quote(s.Cistore), podssh.Quote(s.Status), needs)
	return fmt.Sprintf("(env %s setsid nohup sh %s >%s 2>&1 </dev/null &)", env, GuardPath, LogPath)
}

// LookCommand runs the look as whoever runs the command, for at most limit; it carries the script, so the pod keeps
// nothing for it. The exit status is the look's: 0 only when nothing is unpushed (124: it ran out of time).
func LookCommand(limit time.Duration, repos []string) string {
	words := make([]string, len(repos))
	for i, r := range repos {
		words[i] = podssh.Quote(r)
	}
	return fmt.Sprintf("timeout %d sh -c %s %s %s", int(limit.Seconds()), podssh.Quote(lookScript), lookName, strings.Join(words, " "))
}

// ProbeCommand, run as root, prints "working" when the work user runs a program that is no work to ignore, else "idle":
// the guard's own test of it.
func ProbeCommand(workUser string, ignore []string) string {
	return fmt.Sprintf("GUARD_SOURCED=1 WORK_USER=%s IGNORE=%s sh -c %s", podssh.Quote(workUser), podssh.Quote(strings.Join(ignore, " ")),
		podssh.Quote(GuardScript()+"\nif work_active; then echo working; else echo idle; fi\n"))
}
