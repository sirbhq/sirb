package cloud

import (
	"context"
	"errors"
	"strings"

	"github.com/sirbhq/sirb/internal/config"
)

// Hetzner builds a Hetzner provider from a token that is not in the keychain yet.
func Hetzner(c config.Cloud, token string) Provider {
	return newHetzner(hetznerBase(), token, c.Region, c.Type)
}

// CheckAWS verifies the profile can call AWS and returns the region to use:
// c.Region, else the profile's configured region.
func CheckAWS(ctx context.Context, c config.Cloud) (string, error) {
	a := newAWS(c)
	a.region = "" // sts needs no region
	if err := a.run(ctx, nil, "sts", "get-caller-identity"); err != nil {
		return "", err
	}
	if c.Region != "" {
		return c.Region, nil
	}
	args := []string{"configure", "get", "region"}
	if c.Profile != "" {
		args = append(args, "--profile", c.Profile)
	}
	b, _ := a.output(ctx, args...) // exits 1 when no region is configured
	return strings.TrimSpace(string(b)), nil
}

// GCPInfo is what `sirb cloud add gcp` learned from gcloud.
type GCPInfo struct {
	Account, Project, Zone string
	NoSSHRule              bool // firewall rule default-allow-ssh is missing
}

// CheckGCP verifies an active gcloud account, fills in the project and zone
// from gcloud's config when empty, and looks for the default-allow-ssh rule.
func CheckGCP(ctx context.Context, c config.Cloud) (GCPInfo, error) {
	g := newGCP(c)
	info := GCPInfo{Project: c.Project, Zone: c.Zone}
	b, err := g.output(ctx, "auth", "list", "--filter=status:ACTIVE", "--format=value(account)", "--quiet")
	if err != nil {
		return info, err
	}
	if info.Account = strings.TrimSpace(string(b)); info.Account == "" {
		return info, errors.New("gcloud is not logged in: run gcloud auth login")
	}
	get := func(key string) string {
		b, _ := g.output(ctx, "config", "get", key, "--quiet")
		return strings.TrimSpace(string(b))
	}
	if info.Project == "" {
		info.Project = get("project")
	}
	if info.Zone == "" {
		info.Zone = get("compute/zone")
	}
	if info.Project == "" {
		return info, errors.New("no GCP project: pass --project or run gcloud config set project ID")
	}
	_, err = g.output(ctx, "compute", "firewall-rules", "describe", "default-allow-ssh", "--project", info.Project, "--format", "json", "--quiet")
	info.NoSSHRule = gcpGone(err, "firewalls/default-allow-ssh")
	return info, nil
}
