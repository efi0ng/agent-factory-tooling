package devpod

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/devpod/config"
	"github.com/efi0ng/agent-factory-tooling/internal/devpod/guard"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/watchdog"
)

// Drop removes a dev pod by name. Without force it first looks at the pod, as the work user, and refuses (Refused) when
// anything is unpushed, a look failed or the pod does not answer. It then releases the pod with removal; when the pool
// does not answer, it clears the pod's lease marker over SSH, and the pod's watchdog removes it. The message is for the
// caller to print; an error says what was not done.
func Drop(ctx context.Context, d Deps, c config.Config, name string, force bool) (string, error) {
	acc, locErr := locate(ctx, d, name)
	if !force {
		if err := lookBeforeDrop(ctx, d, c, name, acc, locErr); err != nil {
			return "", err
		}
	}
	rctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	rel, err := d.Agent.Release(rctx, pool.LeaseIn{V: pool.ProtocolVersion, Pod: name, Remove: true})
	switch {
	case err == nil && rel.OK:
		d.State.Delete(name)
		return "dropped " + name, nil
	case err == nil:
		return "", fmt.Errorf("the pool refused to drop %s: %s", name, rel.Error)
	}
	return clearMarker(ctx, d, name, acc, locErr, err)
}

// locate is where the pod is: the monitor's list, or the record this machine kept when it was brought up.
func locate(ctx context.Context, d Deps, name string) (Access, error) {
	lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	list, err := d.Monitor.List(lctx, pool.ListIn{V: pool.ProtocolVersion})
	if err == nil && list.Error != "" {
		err = errors.New(list.Error)
	}
	if err == nil {
		for _, p := range list.Pods {
			if p.Name == name && p.Kind == pool.KindDev {
				return Access{Address: p.Address, Port: p.Port, User: p.User, HostKey: p.HostKey}, nil
			}
		}
		d.State.Delete(name)
		return Access{}, fmt.Errorf("the pool lists no dev pod %s", name)
	}
	if acc, ok := d.State.Load(name); ok {
		return acc, nil
	}
	return Access{}, fmt.Errorf("the pool does not answer (%v) and this machine has no record of %s", err, name)
}

func lookBeforeDrop(ctx context.Context, d Deps, c config.Config, name string, acc Access, locErr error) error {
	cannot := func(why string) error {
		return Refused{fmt.Sprintf("cannot look at %s for unpushed work: %s; --force drops it anyway", name, why)}
	}
	switch {
	case locErr != nil && !acc.Usable():
		return cannot(locErr.Error())
	case !acc.Usable():
		return cannot("the pool gave no address or host key for it")
	}
	lines, rc, err := look(ctx, d, c, acc)
	switch {
	case err != nil:
		return cannot("the pod does not answer (" + err.Error() + ")")
	case rc == 0:
		return nil
	case lines == "":
		return Refused{fmt.Sprintf("the look at %s for unpushed work failed (exit %d), so its work counts as unpushed; --force drops it anyway", name, rc)}
	}
	return Refused{fmt.Sprintf("%s holds unpushed work:\n%s\n--force drops it anyway", name, lines)}
}

// look is the look at unpushed work, as the work user: what it printed, its exit status, and an error when the pod could
// not be used.
func look(ctx context.Context, d Deps, c config.Config, acc Access) (string, int, error) {
	lctx, cancel := context.WithTimeout(ctx, lookLimit+30*time.Second)
	defer cancel()
	var out bytes.Buffer
	rc, err := d.Dial(AsWork, acc).Exec(lctx, guard.LookCommand(lookLimit, c.Repos), nil, &out)
	return tailLines(out.String(), 30), rc, err
}

// clearMarker is the way out when the pool does not answer: the pod's own watchdog removes it a minute after its lease
// marker goes.
func clearMarker(ctx context.Context, d Deps, name string, acc Access, locErr, poolErr error) (string, error) {
	still := fmt.Sprintf("the pool did not answer (%v) and the pod %s could not be reached: it is still running and ends at the pool's cap on its age", poolErr, name)
	if !acc.Usable() {
		return "", errors.New(still)
	}
	mctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var out bytes.Buffer
	rc, err := d.Dial(AsRoot, acc).Exec(mctx, watchdog.UnmarkCommand(), nil, &out)
	if err != nil || rc != 0 {
		return "", errors.New(still)
	}
	d.State.Delete(name)
	return fmt.Sprintf("the pool did not answer (%v): the lease marker of %s is cleared, and the pod removes itself within minutes", strings.TrimSpace(poolErr.Error()), name), nil
}
