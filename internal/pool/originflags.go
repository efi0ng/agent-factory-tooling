package pool

import (
	"flag"
	"fmt"
	"os"
)

// OriginFlags adds --asked-by and --asked-for to f, for a command that asks the pool for a pod. The function it returns,
// called once f is parsed, gives the request's origin: the two flags and this machine's host name, or nil when neither
// flag was given (the pool then reads "unknown").
func OriginFlags(f *flag.FlagSet) func() (*Origin, error) {
	var by, forWhat string
	f.StringVar(&by, "asked-by", "", "who asks for the pod, for its record: session, daemon or schedule")
	f.StringVar(&forWhat, "asked-for", "", "what the pod is for, for its record: an issue or a pull request")
	return func() (*Origin, error) {
		switch by {
		case "", OriginSession, OriginDaemon, OriginSchedule:
		default:
			return nil, fmt.Errorf("--asked-by is session, daemon or schedule, not %q", by)
		}
		if by == "" && forWhat == "" {
			return nil, nil
		}
		machine, _ := os.Hostname()
		return &Origin{By: by, Machine: machine, For: forWhat}, nil
	}
}
