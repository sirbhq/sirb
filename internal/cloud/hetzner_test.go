package cloud

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zalando/go-keyring"
)

type rec struct {
	mu   sync.Mutex
	reqs []string
	body map[string]any
}

func fake(t *testing.T, r *rec, h http.HandlerFunc) *hetzner {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.mu.Lock()
		r.reqs = append(r.reqs, q.Method+" "+q.URL.RequestURI())
		r.mu.Unlock()
		if q.Header.Get("Authorization") != "Bearer tok" && q.Header.Get("X-Bad") == "" {
			w.WriteHeader(401)
			return
		}
		h(w, q)
	}))
	t.Cleanup(s.Close)
	return newHetzner(s.URL, "tok", "nbg1", "")
}

const typesJSON = `{"server_types":[
 {"name":"cx11","cores":1,"memory":2,"cpu_type":"shared","architecture":"x86","deprecated":false,"prices":[{"location":"nbg1","price_hourly":{"gross":"0.001"}}]},
 {"name":"old","cores":2,"memory":4,"cpu_type":"shared","architecture":"x86","deprecated":true,"prices":[{"location":"nbg1","price_hourly":{"gross":"0.001"}}]},
 {"name":"arm","cores":2,"memory":4,"cpu_type":"shared","architecture":"arm","deprecated":false,"prices":[{"location":"nbg1","price_hourly":{"gross":"0.001"}}]},
 {"name":"big","cores":4,"memory":8,"cpu_type":"shared","architecture":"x86","deprecated":false,"prices":[{"location":"nbg1","price_hourly":{"gross":"0.02"}}]},
 {"name":"cx22","cores":2,"memory":4,"cpu_type":"shared","architecture":"x86","deprecated":false,"prices":[{"location":"fsn1","price_hourly":{"gross":"0.0001"}},{"location":"nbg1","price_hourly":{"gross":"0.01"}}]},
 {"name":"cx23","cores":2,"memory":4,"cpu_type":"shared","architecture":"x86","deprecated":false,"prices":[{"location":"nbg1","price_hourly":{"gross":"0.005"}}]}
]}`

const serverJSON = `{"server":{"id":42,"name":"hetzner-1","status":"initializing","labels":{"sirb":"hetzner-1"},"public_net":{"ipv4":{"ip":"1.2.3.4"}},"server_type":{"architecture":"x86"}}}`

func TestHetznerCreateLabelsAndUserData(t *testing.T) {
	r := &rec{}
	h := fake(t, r, func(w http.ResponseWriter, q *http.Request) {
		switch {
		case q.URL.Path == "/server_types":
			io.WriteString(w, typesJSON)
		case q.URL.Path == "/ssh_keys" && q.Method == "GET":
			io.WriteString(w, `{"ssh_keys":[]}`)
		case q.URL.Path == "/ssh_keys" && q.Method == "POST":
			io.WriteString(w, `{"ssh_key":{"id":7}}`)
		case q.URL.Path == "/servers" && q.Method == "POST":
			b, _ := io.ReadAll(q.Body)
			json.Unmarshal(b, &r.body)
			io.WriteString(w, serverJSON)
		default:
			w.WriteHeader(500)
		}
	})
	in, err := h.Create(context.Background(), CreateReq{Name: "hetzner-1", UserData: "#cloud-config", PubKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGJ0ZXN0a2V5dGVzdGtleXRlc3RrZXl0ZXN0a2V5 me"})
	if err != nil {
		t.Fatal(err)
	}
	if in.IP != "1.2.3.4" || in.ID != "42" {
		t.Fatalf("got %+v", in)
	}
	if r.body["user_data"] != "#cloud-config" || r.body["image"] != "ubuntu-24.04" || r.body["location"] != "nbg1" || r.body["server_type"] != "cx23" {
		t.Fatalf("body %v", r.body)
	}
	if r.body["labels"].(map[string]any)["sirb"] != "hetzner-1" {
		t.Fatalf("labels %v", r.body["labels"])
	}
	if k := r.body["ssh_keys"].([]any); len(k) != 1 || k[0].(float64) != 7 {
		t.Fatalf("ssh_keys %v", k)
	}
}

func TestHetznerPicksCheapestType(t *testing.T) {
	r := &rec{}
	h := fake(t, r, func(w http.ResponseWriter, q *http.Request) { io.WriteString(w, typesJSON) })
	n, p, err := h.pickType(context.Background())
	if err != nil || n != "cx23" {
		t.Fatalf("got %q %v %v", n, p, err)
	}
	got, err := h.Price(context.Background())
	if err != nil || got < 0.0054 || got > 0.0056 {
		t.Fatalf("price %v %v", got, err)
	}
}

func TestHetznerGetGone(t *testing.T) {
	h := fake(t, &rec{}, func(w http.ResponseWriter, q *http.Request) { w.WriteHeader(404) })
	in, err := h.Get(context.Background(), "9")
	if err != nil || in.State != "gone" {
		t.Fatalf("got %+v %v", in, err)
	}
}

func TestHetznerBadToken(t *testing.T) {
	h := fake(t, &rec{}, func(w http.ResponseWriter, q *http.Request) {})
	h.token = "wrong"
	_, err := h.List(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Hetzner token was refused") {
		t.Fatalf("got %v", err)
	}
}

// 403 is not a bad token (e.g. a resource limit): Hetzner's own message shows.
func TestHetzner403ShowsMessage(t *testing.T) {
	h := fake(t, &rec{}, func(w http.ResponseWriter, q *http.Request) {
		w.WriteHeader(403)
		io.WriteString(w, `{"error":{"code":"resource_limit_exceeded","message":"server limit reached"}}`)
	})
	_, err := h.List(context.Background())
	if err == nil || err.Error() != "Hetzner: server limit reached" {
		t.Fatalf("got %v", err)
	}
}

func TestHetznerListOnlyLabelled(t *testing.T) {
	r := &rec{}
	h := fake(t, r, func(w http.ResponseWriter, q *http.Request) {
		io.WriteString(w, `{"servers":[`+strings.TrimSuffix(strings.TrimPrefix(serverJSON, `{"server":`), `}`)+`]}`)
	})
	l, err := h.List(context.Background())
	if err != nil || len(l) != 1 || l[0].Label != "hetzner-1" {
		t.Fatalf("got %+v %v", l, err)
	}
	if !strings.Contains(r.reqs[0], "label_selector=sirb") {
		t.Fatalf("req %v", r.reqs)
	}
}

func TestStartAndStops(t *testing.T) {
	h := newHetzner("http://x", "tok", "", "")
	if h.Start(context.Background(), "1") != ErrNoStop || h.Stops() {
		t.Fatal("hetzner should not stop")
	}
}

func TestTokenRoundTrip(t *testing.T) {
	keyring.MockInit()
	if err := SetToken("acct", "s3"); err != nil {
		t.Fatal(err)
	}
	if v, err := Token("acct"); err != nil || v != "s3" {
		t.Fatalf("got %q %v", v, err)
	}
	if err := RemoveToken("acct"); err != nil {
		t.Fatal(err)
	}
	if _, err := Token("acct"); err == nil {
		t.Fatal("want error")
	}
}

const pricedServer = `{"id":5,"name":"a","status":"running","labels":{"sirb":"a"},"public_net":{"ipv4":{"ip":"9.9.9.9"}},"datacenter":{"location":{"name":"fsn1"}},"server_type":{"name":"cx22","architecture":"x86","prices":[{"location":"nbg1","price_hourly":{"gross":"0.01"}},{"location":"fsn1","price_hourly":{"gross":"0.02"}}]}}`

func TestHetznerInstancePrices(t *testing.T) {
	h := fake(t, &rec{}, func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/servers" {
			io.WriteString(w, `{"servers":[`+pricedServer+`]}`)
			return
		}
		io.WriteString(w, `{"server":`+pricedServer+`}`)
	})
	l, err := h.List(context.Background())
	if err != nil || len(l) != 1 || l[0].PriceUSD < 0.0219 || l[0].PriceUSD > 0.0221 {
		t.Fatalf("list %+v %v", l, err)
	}
	g, err := h.Get(context.Background(), "5")
	if err != nil || g.PriceUSD < 0.0219 || g.PriceUSD > 0.0221 {
		t.Fatalf("get %+v %v", g, err)
	}
}
