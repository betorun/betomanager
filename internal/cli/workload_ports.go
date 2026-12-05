package cli

import (
	"errors"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/thekrauss/kubemanager/internal/cli/api"
	"github.com/thekrauss/kubemanager/internal/cli/i18n"
	"github.com/thekrauss/kubemanager/internal/cli/ui"
)

// Ports publics TCP et UDP d'un conteneur (ADR 0027) : le port du conteneur
// est ouvert à Internet sur un port public attribué par la plateforme.

// parsePublishSpec : « 9000 », « tcp:9000 », « udp:27015 » ou « 27015/udp ».
// Sans protocole : TCP.
func parsePublishSpec(raw string) (api.PublicPortSpec, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	proto, port := "tcp", s
	if p, rest, ok := strings.Cut(s, ":"); ok {
		proto, port = p, rest
	} else if rest, p, ok := strings.Cut(s, "/"); ok {
		proto, port = p, rest
	}
	if proto != "tcp" && proto != "udp" {
		return api.PublicPortSpec{}, errors.New(i18n.T("wl.ports.bad_spec", raw))
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return api.PublicPortSpec{}, errors.New(i18n.T("wl.ports.bad_spec", raw))
	}
	return api.PublicPortSpec{Protocol: proto, Port: n}, nil
}

func parsePublishSpecs(raw []string) ([]api.PublicPortSpec, error) {
	out := make([]api.PublicPortSpec, 0, len(raw))
	for _, r := range raw {
		spec, err := parsePublishSpec(r)
		if err != nil {
			return nil, err
		}
		out = append(out, spec)
	}
	return out, nil
}

func portLabel(proto string, port int) string {
	return strings.ToUpper(proto) + " " + strconv.Itoa(port)
}

// specsOfPorts : liste publiée actuelle, telle que l'API l'attend.
func specsOfPorts(ports []api.PublicPortView) []api.PublicPortSpec {
	out := make([]api.PublicPortSpec, 0, len(ports))
	for _, p := range ports {
		out = append(out, api.PublicPortSpec{Protocol: p.Protocol, Port: p.ContainerPort})
	}
	return out
}

func hasSpec(list []api.PublicPortSpec, s api.PublicPortSpec) bool {
	for _, p := range list {
		if p.Protocol == s.Protocol && p.Port == s.Port {
			return true
		}
	}
	return false
}

// printPublicPorts : tableau des ports publiés, ou l'état « sur demande ».
func printPublicPorts(p *ui.Printer, name string, res *api.PublicPortsResponse) error {
	if len(res.Ports) == 0 {
		if !res.Enabled {
			p.Hint(i18n.T("wl.ports.on_request"))
			return nil
		}
		p.Hint(i18n.T("wl.ports.empty", name))
		return nil
	}
	t := p.Table(i18n.T("col.ports.proto"), i18n.T("col.ports.address"), i18n.T("col.ports.container"))
	for _, port := range res.Ports {
		addr := port.Address
		if addr == "" {
			addr = strconv.Itoa(port.PublicPort)
		}
		t.Row(strings.ToUpper(port.Protocol), addr, strconv.Itoa(port.ContainerPort))
	}
	if err := t.Flush(); err != nil {
		return err
	}
	p.Hint(i18n.T("wl.ports.usage", len(res.Ports), res.MaxPerWorkload, res.ProjectUsed, res.ProjectMax))
	return nil
}

// newWorkloadsPorts : « workloads ports ».
func newWorkloadsPorts() *cobra.Command {
	c := &cobra.Command{Use: "ports", Aliases: []string{"port"}, Short: i18n.T("wl.ports.short"),
		Long: i18n.T("wl.ports.long"),
		Example: "betorun workloads ports publish game udp:27015\n" +
			"betorun workloads ports publish broker 1883 tcp:8883\n" +
			"betorun workloads ports list game\n" +
			"betorun workloads ports unpublish game udp:27015\n" +
			"# " + i18n.T("ex.ports.deploy") + "\n" +
			"betorun workloads deploy -n game -i acme/game:1 --kind worker --publish udp:27015"}
	c.AddCommand(&cobra.Command{
		Use: "list " + i18n.T("arg.name"), Short: i18n.T("wl.ports.list.short"), Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, w, err := workloadByName(cmd, args[0])
			if err != nil {
				return err
			}
			res, err := cl.ListPublicPorts(cmd.Context(), w.ID.String())
			if err != nil {
				return err
			}
			if done, err := wantJSON(cmd, res); done {
				return err
			}
			return printPublicPorts(printer(cmd), args[0], res)
		},
	}, &cobra.Command{
		Use: "publish " + i18n.T("arg.name") + " " + i18n.T("arg.port_spec") + "...", Short: i18n.T("wl.ports.publish.short"),
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			add, err := parsePublishSpecs(args[1:])
			if err != nil {
				return err
			}
			cl, w, err := workloadByName(cmd, args[0])
			if err != nil {
				return err
			}
			cur, err := cl.ListPublicPorts(cmd.Context(), w.ID.String())
			if err != nil {
				return err
			}
			have := specsOfPorts(cur.Ports)
			want, fresh := have, []api.PublicPortSpec{}
			for _, s := range add {
				if !hasSpec(want, s) {
					want = append(want, s)
					fresh = append(fresh, s)
				}
			}
			res, err := cl.SetPublicPorts(cmd.Context(), w.ID.String(), want)
			if err != nil {
				return err
			}
			if done, err := wantJSON(cmd, res); done {
				return err
			}
			p := printer(cmd)
			for _, port := range res.Ports {
				label := portLabel(port.Protocol, port.ContainerPort)
				switch spec := (api.PublicPortSpec{Protocol: port.Protocol, Port: port.ContainerPort}); {
				case hasSpec(fresh, spec):
					p.Success(i18n.T("wl.ports.published", label, port.Address))
				case hasSpec(add, spec):
					p.Hint(i18n.T("wl.ports.already", label, port.Address))
				}
			}
			if len(fresh) > 0 {
				p.Warn(i18n.T("wl.ports.warning"))
			}
			return nil
		},
	}, &cobra.Command{
		Use: "unpublish " + i18n.T("arg.name") + " " + i18n.T("arg.port_spec") + "...", Aliases: []string{"remove"},
		Short: i18n.T("wl.ports.unpublish.short"), Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			drop, err := parsePublishSpecs(args[1:])
			if err != nil {
				return err
			}
			cl, w, err := workloadByName(cmd, args[0])
			if err != nil {
				return err
			}
			cur, err := cl.ListPublicPorts(cmd.Context(), w.ID.String())
			if err != nil {
				return err
			}
			have := specsOfPorts(cur.Ports)
			for _, s := range drop {
				if !hasSpec(have, s) {
					return errors.New(i18n.T("wl.ports.not_found", portLabel(s.Protocol, s.Port), args[0]))
				}
			}
			keep := make([]api.PublicPortSpec, 0, len(have))
			for _, s := range have {
				if !hasSpec(drop, s) {
					keep = append(keep, s)
				}
			}
			res, err := cl.SetPublicPorts(cmd.Context(), w.ID.String(), keep)
			if err != nil {
				return err
			}
			if done, err := wantJSON(cmd, res); done {
				return err
			}
			p := printer(cmd)
			for _, s := range drop {
				p.Success(i18n.T("wl.ports.unpublished", portLabel(s.Protocol, s.Port)))
			}
			p.Hint(i18n.T("wl.ports.renumber"))
			return nil
		},
	})
	return c
}
