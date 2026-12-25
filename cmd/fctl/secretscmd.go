package main

import (
	"encoding/json"
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/secrets"
)

// newSecretsCmd builds `fctl secrets set|list|rm`.
func newSecretsCmd(gf *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "secrets",
		Short: "Store the secrets workers use",
		Long: `secrets manages the values fctl injects into a worker's sandbox as
environment variables when the worker lists them under secrets.

Values come from two providers. An environment variable FCTL_SECRET_<NAME>
(the name in upper case, other characters as underscores) wins over the file
<state-dir>/secrets.yaml, which must have mode 0600. Names must be valid
environment variable names. Values are masked in every log and transcript fctl
writes. See fctl docs secrets.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "set <name>",
		Short: "Store a secret, read from standard input",
		Long: `set stores a secret in <state-dir>/secrets.yaml. The value is read from standard
input: typed without echo on a terminal, or piped (one trailing newline is
dropped).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if err := checkSecretName(name); err != nil {
				return err
			}
			fp, err := secretsFile(gf)
			if err != nil {
				return err
			}
			v, err := readSecret(cmd, "Value for "+name+": ")
			if err != nil {
				return err
			}
			if err := fp.Set(name, v); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "stored %s in %s\n", name, fp.Path)
			return err
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List secret names and where each comes from (never values)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := secretsChain(gf)
			if err != nil {
				return err
			}
			list, err := c.List()
			if err != nil {
				return err
			}
			type row struct {
				Name     string `json:"name"`
				Source   string `json:"source"`
				StoredAt string `json:"storedAt,omitempty"`
			}
			rows := []row{}
			for _, s := range list {
				if secrets.IsInternal(s.Name) {
					continue // shown by fctl auth status
				}
				r := row{Name: s.Name, Source: s.Source}
				if !s.StoredAt.IsZero() {
					r.StoredAt = s.StoredAt.Format("2006-01-02")
				}
				rows = append(rows, r)
			}
			out := cmd.OutOrStdout()
			if gf.output == outputJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(map[string]any{"secrets": rows})
			}
			if len(rows) == 0 {
				_, err := fmt.Fprintln(out, "no secrets stored")
				return err
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "NAME\tSOURCE\tSTORED")
			for _, r := range rows {
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", r.Name, r.Source, r.StoredAt)
			}
			return tw.Flush()
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "rm <name>",
		Short: "Remove a secret from the secrets file",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if err := checkSecretName(name); err != nil {
				return err
			}
			fp, err := secretsFile(gf)
			if err != nil {
				return err
			}
			ok, err := fp.Remove(name)
			if err != nil {
				return err
			}
			if !ok {
				msg := fmt.Sprintf("%s is not in %s", name, fp.Path)
				if _, inEnv, _ := (secrets.EnvProvider{}).Get(name); inEnv {
					msg += fmt.Sprintf("; it comes from the environment variable %s", secrets.EnvName(name))
				}
				return failed(fmt.Errorf("%s", msg))
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "removed %s from %s\n", name, fp.Path)
			return err
		},
	})
	return cmd
}

func checkSecretName(name string) error {
	if secrets.IsInternal(name) {
		return fmt.Errorf("%q is reserved for fctl; use `fctl auth login` or `fctl auth github`", name)
	}
	if !secrets.ValidEnvName(name) {
		return fmt.Errorf("invalid secret name %q: fctl injects secrets as environment variables, so a name must match ^[A-Za-z_][A-Za-z0-9_]*$", name)
	}
	return nil
}
