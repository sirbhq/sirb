// Package cloud creates and manages Cloud Machines at a cloud provider.
package cloud

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/sirbhq/sirb/internal/config"
	"github.com/zalando/go-keyring"
)

type State string

const (
	Running  State = "running"
	Stopped  State = "stopped"
	Starting State = "starting"
	Stopping State = "stopping"
	Gone     State = "gone"
)

type Instance struct {
	ID, Name, IP string
	State        State
	PriceUSD     float64
	Arch         string
	Label        string
}

type CreateReq struct {
	Name, UserData string
	PubKey         string
}

type Provider interface {
	// Create returns once the provider accepted it; IP may be empty.
	Create(ctx context.Context, r CreateReq) (Instance, error)
	// Get reports State "gone" (and a nil error) when the instance no longer exists.
	Get(ctx context.Context, id string) (Instance, error)
	// Start fails with ErrNoStop on providers without a stopped state.
	Start(ctx context.Context, id string) error
	// Delete of a gone instance is not an error.
	Delete(ctx context.Context, id string) error
	// List returns only instances labelled sirb=*.
	List(ctx context.Context) ([]Instance, error)
	// Price is USD/hour of the account's default type.
	Price(ctx context.Context) (float64, error)
	// Stops is true when idle means stop (AWS, GCP), false when it means delete (Hetzner).
	Stops() bool
}

var ErrNoStop = errors.New("this provider has no stopped state")

// EURtoUSD is a fixed rate, a few % off at most; fetch a daily rate if limits need precision.
const EURtoUSD = 1.10

// For returns the provider for a cloud account.
func For(c config.Cloud) (Provider, error) {
	switch c.Provider {
	case "hetzner":
		tok, err := Token(c.Name)
		if err != nil {
			return nil, fmt.Errorf("cloud %q: no Hetzner token saved: %w", c.Name, err)
		}
		return newHetzner(hetznerBase(), tok, c.Region, c.Type), nil
	case "gcp":
		return newGCP(c), nil
	case "aws":
		return newAWS(c), nil
	}
	return nil, fmt.Errorf("unknown provider %q", c.Provider)
}

func hetznerBase() string {
	if b := os.Getenv("SIRB_HETZNER_API"); b != "" {
		return b
	}
	return "https://api.hetzner.cloud/v1"
}

func service() string {
	if s := os.Getenv("SIRB_KEYCHAIN_SERVICE"); s != "" {
		return s
	}
	return "sirb-cloud"
}

// Token reads a cloud account's API token from the keychain.
func Token(account string) (string, error) { return keyring.Get(service(), account) }

func SetToken(account, token string) error { return keyring.Set(service(), account, token) }

func RemoveToken(account string) error { return keyring.Delete(service(), account) }
