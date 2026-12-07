package cloud

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type hetzner struct {
	base, token, loc, typ string
	hc                    *http.Client
}

func newHetzner(base, token, loc, typ string) *hetzner {
	if loc == "" {
		loc = "nbg1"
	}
	return &hetzner{base: strings.TrimSuffix(base, "/"), token: token, loc: loc, typ: typ, hc: &http.Client{Timeout: 30 * time.Second}}
}

func (h *hetzner) Stops() bool { return false }

func (h *hetzner) Start(context.Context, string) error { return ErrNoStop }

var errNotFound = errors.New("not found")

// do sends a JSON request and decodes the reply into out (nil to ignore it).
func (h *hetzner) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, h.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := h.hc.Do(req)
	if err != nil {
		return fmt.Errorf("Hetzner: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return errors.New("the Hetzner token was refused; check it with `sirb cloud add` or create a new one in the Hetzner console")
	case resp.StatusCode == 404:
		return errNotFound
	case resp.StatusCode >= 300:
		var e struct{ Error struct{ Message string } }
		json.Unmarshal(b, &e)
		if e.Error.Message == "" {
			e.Error.Message = resp.Status
		}
		return fmt.Errorf("Hetzner: %s", e.Error.Message)
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

type hServer struct {
	ID        int64             `json:"id"`
	Name      string            `json:"name"`
	Status    string            `json:"status"`
	Labels    map[string]string `json:"labels"`
	PublicNet struct {
		IPv4 struct{ IP string } `json:"ipv4"`
	} `json:"public_net"`
	Datacenter struct {
		Location struct{ Name string } `json:"location"`
	} `json:"datacenter"`
	ServerType hType `json:"server_type"`
}

// instance converts a server; loc is the fallback location for pricing.
func (s hServer) instance(loc string) Instance {
	if l := s.Datacenter.Location.Name; l != "" {
		loc = l
	}
	price, _ := s.ServerType.priceIn(loc)
	st := map[string]State{"running": Running, "off": Stopped, "initializing": Starting, "starting": Starting, "stopping": Stopping, "deleting": Stopping}[s.Status]
	if st == "" {
		st = Starting
	}
	return Instance{ID: strconv.FormatInt(s.ID, 10), Name: s.Name, IP: s.PublicNet.IPv4.IP, State: st, Arch: s.ServerType.Architecture, PriceUSD: price * EURtoUSD, Label: s.Labels["sirb"]}
}

type hType struct {
	Name         string `json:"name"`
	Cores        int    `json:"cores"`
	Memory       float64
	CPUType      string `json:"cpu_type"`
	Architecture string
	Deprecated   bool
	Deprecation  *struct{} `json:"deprecation"`
	Prices       []struct {
		Location    string
		PriceHourly struct{ Gross string } `json:"price_hourly"`
	}
}

// priceIn returns the hourly gross price in EUR at loc, and whether it is offered there.
func (t hType) priceIn(loc string) (float64, bool) {
	for _, p := range t.Prices {
		if p.Location == loc {
			f, err := strconv.ParseFloat(p.PriceHourly.Gross, 64)
			return f, err == nil
		}
	}
	return 0, false
}

// pickType returns the configured type, or the cheapest suitable one, with its hourly EUR price.
func (h *hetzner) pickType(ctx context.Context) (string, float64, error) {
	var r struct {
		Types []hType `json:"server_types"`
	}
	if err := h.do(ctx, "GET", "/server_types?per_page=50", nil, &r); err != nil {
		return "", 0, err
	}
	best, bestP := "", 0.0
	for _, t := range r.Types {
		p, ok := t.priceIn(h.loc)
		if h.typ != "" {
			if t.Name == h.typ && ok {
				return t.Name, p, nil
			}
			continue
		}
		if !ok || t.Deprecated || t.Deprecation != nil || t.CPUType != "shared" || t.Architecture != "x86" || t.Cores < 2 || t.Memory < 4 {
			continue
		}
		if best == "" || p < bestP {
			best, bestP = t.Name, p
		}
	}
	if best == "" {
		if h.typ != "" {
			return "", 0, fmt.Errorf("Hetzner server type %q is not offered in %s", h.typ, h.loc)
		}
		return "", 0, fmt.Errorf("Hetzner has no suitable server type in %s", h.loc)
	}
	return best, bestP, nil
}

func (h *hetzner) Price(ctx context.Context) (float64, error) {
	_, p, err := h.pickType(ctx)
	return p * EURtoUSD, err
}

// fingerprint is the MD5 colon-hex fingerprint Hetzner uses for ssh keys.
func fingerprint(pub string) (string, error) {
	f := strings.Fields(pub)
	if len(f) < 2 {
		return "", errors.New("malformed public key")
	}
	raw, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil {
		return "", err
	}
	sum := md5.Sum(raw)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02x", b)
	}
	return strings.Join(parts, ":"), nil
}

// sshKey returns the id of the uploaded key, uploading it as "sirb" the first time.
func (h *hetzner) sshKey(ctx context.Context, pub string) (int64, error) {
	fp, err := fingerprint(pub)
	if err != nil {
		return 0, err
	}
	var l struct {
		Keys []struct{ ID int64 } `json:"ssh_keys"`
	}
	if err := h.do(ctx, "GET", "/ssh_keys?fingerprint="+url.QueryEscape(fp), nil, &l); err != nil {
		return 0, err
	}
	if len(l.Keys) > 0 {
		return l.Keys[0].ID, nil
	}
	var c struct {
		Key struct{ ID int64 } `json:"ssh_key"`
	}
	err = h.do(ctx, "POST", "/ssh_keys", map[string]string{"name": "sirb", "public_key": strings.TrimSpace(pub)}, &c)
	return c.Key.ID, err
}

func (h *hetzner) Create(ctx context.Context, r CreateReq) (Instance, error) {
	typ, price, err := h.pickType(ctx)
	if err != nil {
		return Instance{}, err
	}
	key, err := h.sshKey(ctx, r.PubKey)
	if err != nil {
		return Instance{}, err
	}
	var out struct {
		Server hServer `json:"server"`
	}
	err = h.do(ctx, "POST", "/servers", map[string]any{
		"name": r.Name, "server_type": typ, "location": h.loc, "image": "ubuntu-24.04",
		"labels": map[string]string{"sirb": r.Name}, "user_data": r.UserData, "ssh_keys": []int64{key},
	}, &out)
	if err != nil {
		return Instance{}, err
	}
	in := out.Server.instance(h.loc)
	if in.PriceUSD == 0 {
		in.PriceUSD = price * EURtoUSD
	}
	return in, nil
}

func (h *hetzner) Get(ctx context.Context, id string) (Instance, error) {
	var out struct {
		Server hServer `json:"server"`
	}
	if err := h.do(ctx, "GET", "/servers/"+id, nil, &out); err != nil {
		if errors.Is(err, errNotFound) {
			return Instance{ID: id, State: Gone}, nil
		}
		return Instance{}, err
	}
	return out.Server.instance(h.loc), nil
}

func (h *hetzner) Delete(ctx context.Context, id string) error {
	if err := h.do(ctx, "DELETE", "/servers/"+id, nil, nil); err != nil && !errors.Is(err, errNotFound) {
		return err
	}
	return nil
}

func (h *hetzner) List(ctx context.Context) ([]Instance, error) {
	var out struct {
		Servers []hServer `json:"servers"`
	}
	if err := h.do(ctx, "GET", "/servers?per_page=50&label_selector=sirb", nil, &out); err != nil {
		return nil, err
	}
	var l []Instance
	for _, s := range out.Servers {
		l = append(l, s.instance(h.loc))
	}
	return l, nil
}
