// Package vast is Vast.ai's REST API as a provider.API. Vast rents out listings of single machines, so an Offer is one
// listing. Its key sees the whole account: the pool's prefix guard (provider.Rental) is what keeps other pods safe.
package vast

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/efi0ng/agent-factory-tooling/internal/podssh"
	"github.com/efi0ng/agent-factory-tooling/internal/provider"
	"github.com/efi0ng/agent-factory-tooling/internal/provider/rest"
	"github.com/efi0ng/agent-factory-tooling/internal/watchdog"
)

// BaseURL is Vast.ai's API. The list of instances is v1 (v0 answers 410 since 2026-12-07); every other call is v0.
const BaseURL = "https://console.vast.ai/api"

// selfRemoval uses what Vast puts in the container's first process: the instance's own id and key, which reach only
// that instance. The answer goes to the instance log: the only record of why a removal failed.
const selfRemoval = `  vast_id=$(pod_env CONTAINER_ID); vast_key=$(pod_env CONTAINER_API_KEY)
  code=$(curl -s -o /dev/null -w "%{http_code}" -X DELETE -H "Authorization: Bearer $vast_key" "https://console.vast.ai/api/v0/instances/$vast_id/")
  echo "self-removal of instance ${vast_id:-?}: HTTP $code"
  [ "$code" = 200 ]`

// stopped are the statuses of an instance that will not come up.
var stopped = map[string]bool{"exited": true, "stopped": true, "offline": true}

// Launch modes. ModeSSH is Vast's SSH launcher: it runs the SSH server and the keys, and onstart is its hook. ModeArgs
// is entrypoint mode: the image's entrypoint is given the boot script and the pod runs its own SSH server, as on RunPod,
// so an image that already holds sshd boots with no download.
const (
	ModeSSH  = "ssh_direc"
	ModeArgs = "args"
)

// API is Vast.ai with one account key.
type API struct {
	c    *rest.Client
	mode string
}

// New is Vast.ai at base (BaseURL, or a test's server), in ModeSSH.
func New(base, key string) *API { return &API{c: rest.New(base, key, "Vast.ai"), mode: ModeSSH} }

// SetLaunchMode picks how pods are launched; "" keeps the default, ModeSSH.
func (a *API) SetLaunchMode(mode string) error {
	switch mode {
	case "":
	case ModeSSH, ModeArgs:
		a.mode = mode
	default:
		return fmt.Errorf("launch_mode %q is not %q or %q", mode, ModeSSH, ModeArgs)
	}
	return nil
}

// Rest is the HTTP client, for a test to adjust.
func (a *API) Rest() *rest.Client { return a.c }

func (a *API) Name() string        { return "vast" }
func (a *API) OwnSSH() bool        { return a.mode == ModeArgs }
func (a *API) SelfRemoval() string { return selfRemoval }

// query asks Vast for what we would rent: free, verified data-centre single-card listings of the allowed cards, with
// the host's resources and a driver new enough. The filters are asked of Vast because the fields come back empty on some.
func query(w provider.Want) map[string]any {
	q := map[string]any{
		"datacenter": map[string]any{"eq": true}, "verified": map[string]any{"eq": true},
		"rentable": map[string]any{"eq": true}, "rented": map[string]any{"eq": false},
		"type": "on-demand", "num_gpus": map[string]any{"eq": 1},
		"gpu_name": map[string]any{"in": w.Cards}, "order": [][]string{{"dph_total", "asc"}}, "limit": 200,
	}
	if cuda, err := strconv.ParseFloat(w.MinCUDA, 64); err == nil {
		q["cuda_max_good"] = map[string]any{"gte": cuda}
	}
	if w.MinVCPUs > 0 {
		q["cpu_cores_effective"] = map[string]any{"gte": w.MinVCPUs}
	}
	if w.MinRAMGB > 0 {
		q["cpu_ram"] = map[string]any{"gte": w.MinRAMGB * 1024}
	}
	return q
}

func (a *API) Offers(ctx context.Context, w provider.Want) ([]provider.Offer, error) {
	q, _ := json.Marshal(query(w))
	var out struct {
		Offers []struct {
			ID      int     `json:"id"`
			GPUName string  `json:"gpu_name"`
			Price   float64 `json:"dph_total"`
		} `json:"offers"`
	}
	if _, err := a.c.Do(ctx, http.MethodGet, "/v0/bundles/?"+url.Values{"q": {string(q)}}.Encode(), nil, &out); err != nil {
		return nil, err
	}
	var offers []provider.Offer
	for _, o := range out.Offers {
		offers = append(offers, provider.Offer{ID: strconv.Itoa(o.ID), Card: o.GPUName, Price: o.Price})
	}
	return offers, nil
}

// createBody is the create request: the boot script is the SSH launcher's onstart hook in ModeSSH, and the arguments
// the image's entrypoint runs in ModeArgs, where "-p 22:22" is Vast's way to map the port and the pod's own sshd takes
// the keys from the environment.
func (a *API) createBody(s provider.Spec) map[string]any {
	body := map[string]any{"client_id": "me", "label": s.Name, "image": s.Image, "disk": s.DiskGB, "runtype": a.mode}
	if a.mode == ModeArgs {
		body["args"] = []string{"bash", "-c", s.Boot}
		body["env"] = map[string]string{"NVIDIA_DRIVER_CAPABILITIES": "all", "-p 22:22": "1", watchdog.KeysVariable: s.KeysB64}
		return body
	}
	body["onstart"] = s.Boot
	body["env"] = map[string]string{"NVIDIA_DRIVER_CAPABILITIES": "all"}
	return body
}

func (a *API) Create(ctx context.Context, o provider.Offer, s provider.Spec) (string, error) {
	body := a.createBody(s)
	var out struct {
		Contract int `json:"new_contract"`
	}
	if _, err := a.c.Do(ctx, http.MethodPut, "/v0/asks/"+url.PathEscape(o.ID)+"/", body, &out); err != nil {
		return "", err
	}
	if out.Contract == 0 {
		return "", errors.New("Vast.ai made an instance but gave no id")
	}
	id := strconv.Itoa(out.Contract)
	for _, key := range s.PublicKeys {
		if a.mode != ModeSSH {
			break
		}
		if _, err := a.c.Do(ctx, http.MethodPost, "/v0/instances/"+id+"/ssh/", map[string]string{"ssh_key": key}, nil); err != nil {
			_ = a.Remove(context.WithoutCancel(ctx), id)
			return "", err
		}
	}
	return id, nil
}

type instance struct {
	ID     int                 `json:"id"`
	Label  string              `json:"label"`
	Status string              `json:"actual_status"`
	IP     string              `json:"public_ipaddr"`
	Price  float64             `json:"dph_total"`
	Ports  map[string][]mapped `json:"ports"`
}

type mapped struct {
	HostPort string `json:"HostPort"`
}

// instances is every instance of the account: v1 gives at most 25 a page, and next_token asks for the next.
func (a *API) instances(ctx context.Context) ([]instance, error) {
	var all []instance
	path := "/v1/instances/"
	for {
		var page struct {
			Instances []instance `json:"instances"`
			NextToken string     `json:"next_token"`
		}
		if _, err := a.c.Do(ctx, http.MethodGet, path, nil, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Instances...)
		if page.NextToken == "" {
			return all, nil
		}
		path = "/v1/instances/?" + url.Values{"after_token": {page.NextToken}}.Encode()
	}
}

func (a *API) Find(ctx context.Context, id string, _ provider.Offer) (*provider.Found, error) {
	all, err := a.instances(ctx)
	if err != nil {
		return nil, err
	}
	for _, i := range all {
		if strconv.Itoa(i.ID) != id {
			continue
		}
		if stopped[i.Status] {
			return nil, fmt.Errorf("the rented instance stopped while starting (%s)", i.Status)
		}
		ports := i.Ports["22/tcp"]
		if i.Status != "running" || i.IP == "" || len(ports) == 0 {
			return nil, nil
		}
		port, err := strconv.Atoi(ports[0].HostPort)
		if err != nil {
			return nil, nil
		}
		return &provider.Found{Target: podssh.Target{Address: strings.TrimSpace(i.IP), Port: port, User: "root"}, Price: i.Price}, nil
	}
	return nil, nil
}

func (a *API) List(ctx context.Context) ([]provider.Listed, error) {
	all, err := a.instances(ctx)
	if err != nil {
		return nil, err
	}
	var listed []provider.Listed
	for _, i := range all {
		listed = append(listed, provider.Listed{ID: strconv.Itoa(i.ID), Name: i.Label})
	}
	return listed, nil
}

func (a *API) Remove(ctx context.Context, id string) error {
	status, err := a.c.Do(ctx, http.MethodDelete, "/v0/instances/"+url.PathEscape(id)+"/", nil, nil)
	if status == http.StatusNotFound {
		return nil
	}
	return err
}
