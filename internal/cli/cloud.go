package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/sirbhq/sirb/internal/cloud"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/spf13/cobra"
	"github.com/zalando/go-keyring"
	"golang.org/x/term"
)

func init() {
	c := &cobra.Command{Use: "cloud", Short: "Connect cloud accounts for Cloud Machines"}

	add := &cobra.Command{Use: "add", Short: "Connect a cloud account"}
	hz := &cobra.Command{
		Use: "hetzner", Short: "Connect a Hetzner Cloud account (token on stdin when not a terminal)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cl := config.Cloud{Provider: "hetzner"}
			cl.Name, cl.Region, cl.Type = flagStr(cmd, "name"), flagStr(cmd, "location"), flagStr(cmd, "type")
			return cloudAddHetzner(cmd, cl)
		},
	}
	hz.Flags().String("name", "hetzner", "name for this account")
	hz.Flags().String("location", "", "Hetzner location (default nbg1)")
	hz.Flags().String("type", "", "server type (default: cheapest suitable)")
	aws := &cobra.Command{
		Use: "aws", Short: "Connect an AWS account through the aws CLI", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cl := config.Cloud{Provider: "aws", Name: flagStr(cmd, "name"), Profile: flagStr(cmd, "profile"), Region: flagStr(cmd, "region"), Type: flagStr(cmd, "type")}
			if err := cloudNameFree(cl.Name); err != nil {
				return err
			}
			region, err := cloud.CheckAWS(cmd.Context(), cl)
			if err != nil {
				return err
			}
			if region == "" {
				return fmt.Errorf("no region for profile %s: pass --region or run aws configure set region R --profile %s", cl.Profile, cl.Profile)
			}
			cl.Region = region
			return cloudSave(cmd, cl, "AWS profile "+cl.Profile+" in "+region)
		},
	}
	aws.Flags().String("name", "aws", "name for this account")
	aws.Flags().String("profile", "default", "AWS CLI profile")
	aws.Flags().String("region", "", "AWS region (default: the profile's)")
	aws.Flags().String("type", "", "instance type (default t3.medium)")
	gcp := &cobra.Command{
		Use: "gcp", Short: "Connect a Google Cloud project through the gcloud CLI", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cl := config.Cloud{Provider: "gcp", Name: flagStr(cmd, "name"), Project: flagStr(cmd, "project"), Zone: flagStr(cmd, "zone"), Type: flagStr(cmd, "type")}
			if err := cloudNameFree(cl.Name); err != nil {
				return err
			}
			info, err := cloud.CheckGCP(cmd.Context(), cl)
			if err != nil {
				return err
			}
			if info.Zone == "" {
				return errors.New("no zone: pass --zone or run gcloud config set compute/zone ZONE")
			}
			cl.Project, cl.Zone = info.Project, info.Zone
			if info.NoSSHRule {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: project %s has no firewall rule default-allow-ssh, so sirb cannot reach new machines over ssh. Create it: gcloud compute firewall-rules create default-allow-ssh --allow tcp:22 --project %s\n", info.Project, info.Project)
			}
			return cloudSave(cmd, cl, "GCP project "+info.Project+" in "+info.Zone+" as "+info.Account)
		},
	}
	gcp.Flags().String("name", "gcp", "name for this account")
	gcp.Flags().String("project", "", "GCP project (default: gcloud's)")
	gcp.Flags().String("zone", "", "GCP zone (default: gcloud's compute/zone)")
	gcp.Flags().String("type", "", "machine type (default e2-medium)")
	add.AddCommand(hz, aws, gcp)

	ls := &cobra.Command{Use: "ls", Short: "List cloud accounts and what runs on them", Args: cobra.NoArgs, RunE: cloudLs}
	rm := &cobra.Command{
		Use: "rm <account>", Short: "Disconnect a cloud account", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g, err := config.LoadGlobal()
			if err != nil {
				return err
			}
			cl, ok := config.FindCloud(g, args[0])
			if !ok {
				return fmt.Errorf("no cloud named %s", args[0])
			}
			if err := config.RemoveCloud(args[0]); err != nil {
				return err
			}
			if cl.Provider == "hetzner" {
				if err := cloud.RemoveToken(args[0]); err != nil && !errors.Is(err, keyring.ErrNotFound) {
					return fmt.Errorf("removed %s but not its token from the keychain: %w", args[0], err)
				}
			}
			return Print(cmd, "removed cloud "+args[0], map[string]string{"removed": args[0]})
		},
	}
	rmi := &cobra.Command{
		Use: "rm-instance <account> <id>", Short: "Delete an instance sirb does not track", Hidden: true, Args: cobra.ExactArgs(2),
		RunE: cloudRmInstance,
	}
	rmi.Flags().Bool("yes", false, "skip the confirmation")
	c.AddCommand(add, ls, rm, rmi)
	root.AddCommand(c)
}

func flagStr(cmd *cobra.Command, name string) string {
	s, _ := cmd.Flags().GetString(name)
	return s
}

func cloudNameFree(name string) error {
	g, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	if _, ok := config.FindCloud(g, name); ok {
		return fmt.Errorf("cloud %s already exists (pick another with --name, or sirb cloud rm %s)", name, name)
	}
	return nil
}

func cloudSave(cmd *cobra.Command, cl config.Cloud, what string) error {
	if err := config.AddCloud(cl); err != nil {
		return err
	}
	return Print(cmd, fmt.Sprintf("connected %s: %s", cl.Name, what), cl)
}

func cloudAddHetzner(cmd *cobra.Command, cl config.Cloud) error {
	if err := cloudNameFree(cl.Name); err != nil {
		return err
	}
	e := cmd.ErrOrStderr()
	fmt.Fprintln(e, "Sign up or log in at https://console.hetzner.cloud/")
	fmt.Fprintln(e, "Create a project named sirb (sirb deletes only what is in it) and a Read & Write API token")
	tok, err := readSecretPrompt(cmd, "Hetzner API token: ")
	if err != nil {
		return err
	}
	if tok == "" {
		return errors.New("no token entered; nothing saved")
	}
	if _, err := cloud.Hetzner(cl, tok).List(cmd.Context()); err != nil {
		return err
	}
	if err := cloud.SetToken(cl.Name, tok); err != nil {
		return fmt.Errorf("could not save the token in the keychain: %w", err)
	}
	if err := config.AddCloud(cl); err != nil {
		cloud.RemoveToken(cl.Name)
		return err
	}
	return Print(cmd, "connected "+cl.Name+": Hetzner token saved in the keychain", cl)
}

type lsInstance struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	IP       string  `json:"ip,omitempty"`
	State    string  `json:"state"`
	PriceUSD float64 `json:"price_usd"`
	Machine  string  `json:"machine,omitempty"`
	Orphan   bool    `json:"orphan,omitempty"`
}

type lsAccount struct {
	Name      string       `json:"name"`
	Provider  string       `json:"provider"`
	Error     string       `json:"error,omitempty"`
	Instances []lsInstance `json:"instances"`
}

var providerLabel = map[string]string{"hetzner": "Hetzner", "aws": "AWS", "gcp": "GCP"}

func cloudLs(cmd *cobra.Command, _ []string) error {
	g, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	accounts := []lsAccount{}
	var sb strings.Builder
	for _, c := range g.Clouds {
		a := lsAccount{Name: c.Name, Provider: c.Provider, Instances: []lsInstance{}}
		fmt.Fprintf(&sb, "%s (%s)\n", c.Name, c.Provider)
		p, err := cloud.For(c)
		var insts []cloud.Instance
		if err == nil {
			insts, err = p.List(cmd.Context())
		}
		if err != nil {
			a.Error = err.Error()
			fmt.Fprintf(&sb, "  error: %s\n", firstLine(err))
		}
		for _, in := range insts {
			li := lsInstance{ID: in.ID, Name: in.Name, IP: in.IP, State: string(in.State), PriceUSD: in.PriceUSD}
			for _, m := range g.Machines {
				if m.Cloud == c.Name && m.Instance == in.ID {
					li.Machine = m.Name
				}
			}
			if li.Machine == "" {
				li.Orphan = true
				fmt.Fprintf(&sb, "  not in sirb's config: %s %s (%s, $%.2f/h). Delete it in the %s console or with `sirb cloud rm-instance %s %s`\n",
					c.Name, in.ID, in.State, in.PriceUSD, providerLabel[c.Provider], c.Name, in.ID)
			} else {
				fmt.Fprintf(&sb, "  %s: %s, $%.2f/h\n", li.Machine, in.State, in.PriceUSD)
			}
			a.Instances = append(a.Instances, li)
		}
		if err == nil && len(insts) == 0 {
			sb.WriteString("  no instances\n")
		}
		accounts = append(accounts, a)
	}
	if len(accounts) == 0 {
		return Print(cmd, "no cloud accounts; connect one with: sirb cloud add hetzner|aws|gcp", accounts)
	}
	return Print(cmd, strings.TrimRight(sb.String(), "\n"), accounts)
}

func cloudRmInstance(cmd *cobra.Command, args []string) error {
	account, id := args[0], args[1]
	g, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	cl, ok := config.FindCloud(g, account)
	if !ok {
		return fmt.Errorf("no cloud named %s", account)
	}
	for _, m := range g.Machines {
		if m.Cloud == account && m.Instance == id {
			return fmt.Errorf("%s is Cloud Machine %s: delete it with sirb machine rm %s", id, m.Name, m.Name)
		}
	}
	p, err := cloud.For(cl)
	if err != nil {
		return err
	}
	insts, err := p.List(cmd.Context())
	if err != nil {
		return err
	}
	found := false
	for _, in := range insts {
		found = found || in.ID == id
	}
	if !found {
		return fmt.Errorf("%s is not a sirb instance in %s (sirb deletes only instances labelled sirb)", id, account)
	}
	if yes, _ := cmd.Flags().GetBool("yes"); !yes {
		f, isFile := cmd.InOrStdin().(*os.File)
		if !isFile || !term.IsTerminal(int(f.Fd())) {
			return errors.New("refusing to delete without a terminal to confirm on: pass --yes")
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "Delete %s in %s for good? Type yes: ", id, account)
		a, _ := bufio.NewReader(f).ReadString('\n')
		if strings.TrimSpace(a) != "yes" {
			return errors.New("not deleted")
		}
	}
	if err := p.Delete(context.WithoutCancel(cmd.Context()), id); err != nil {
		return err
	}
	return Print(cmd, fmt.Sprintf("deleted %s in %s", id, account), map[string]string{"deleted": id, "cloud": account})
}
