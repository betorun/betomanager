package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/thekrauss/kubemanager/internal/cli/api"
	"github.com/thekrauss/kubemanager/internal/cli/mcp"
)

// Outils MCP des ports publics TCP et UDP (ADR 0027).

const portsWarning = "These ports are open to the whole Internet: the service must protect itself (password, allow list); no encryption is added."

// mcpPortSpecs : « ports » donné en liste (["udp:27015", "9000"]) ou en texte
// (« udp:27015, 9000 »).
func mcpPortSpecs(v any) ([]api.PublicPortSpec, error) {
	var raw []string
	switch t := v.(type) {
	case []any:
		for _, x := range t {
			raw = append(raw, fmt.Sprint(x))
		}
	case string:
		for _, x := range strings.FieldsFunc(t, func(r rune) bool { return r == ',' || r == ' ' }) {
			raw = append(raw, x)
		}
	case float64:
		raw = append(raw, fmt.Sprint(int(t)))
	}
	if len(raw) == 0 {
		return nil, errors.New(`"ports" is required, e.g. ["udp:27015", "9000"]`)
	}
	out := make([]api.PublicPortSpec, 0, len(raw))
	for _, r := range raw {
		s, err := parsePublishSpec(r)
		if err != nil {
			return nil, fmt.Errorf("invalid port %q: expected [tcp|udp:]port, e.g. udp:27015", r)
		}
		out = append(out, s)
	}
	return out, nil
}

func (e mcpEnv) portsTarget(ctx context.Context, call mcp.Call) (*mcpCtx, *api.Workload, map[string]any, error) {
	m, in, err := e.session(ctx, call.Arguments, true)
	if err != nil {
		return nil, nil, nil, err
	}
	w, err := m.workload(ctx, str(in["workload"]))
	if err != nil {
		return nil, nil, nil, err
	}
	return m, w, in, nil
}

func portsResult(text string, res *api.PublicPortsResponse) mcp.Result {
	return mcp.Result{Text: text, Structured: res}
}

func portsLines(res *api.PublicPortsResponse) string {
	if len(res.Ports) == 0 {
		return "No published port."
	}
	var b strings.Builder
	for _, p := range res.Ports {
		fmt.Fprintf(&b, "%s %d -> %s\n", strings.ToUpper(p.Protocol), p.ContainerPort, p.Address)
	}
	fmt.Fprintf(&b, "%d/%d ports on this container, %d/%d in the project.", len(res.Ports), res.MaxPerWorkload, res.ProjectUsed, res.ProjectMax)
	return b.String()
}

func (e mcpEnv) listPublicPorts(ctx context.Context, call mcp.Call) (mcp.Result, error) {
	m, w, _, err := e.portsTarget(ctx, call)
	if err != nil {
		return mcp.Result{}, err
	}
	res, err := m.cl.ListPublicPorts(ctx, w.ID.String())
	if err != nil {
		return mcp.Result{}, err
	}
	text := portsLines(res)
	if !res.Enabled {
		text += "\nPublic ports are enabled on request for the organization: the user must contact Bisorun support."
	}
	return portsResult(text, res), nil
}

func (e mcpEnv) publishPorts(ctx context.Context, call mcp.Call) (mcp.Result, error) {
	m, w, in, err := e.portsTarget(ctx, call)
	if err != nil {
		return mcp.Result{}, err
	}
	add, err := mcpPortSpecs(in["ports"])
	if err != nil {
		return mcp.Result{}, err
	}
	cur, err := m.cl.ListPublicPorts(ctx, w.ID.String())
	if err != nil {
		return mcp.Result{}, err
	}
	want := specsOfPorts(cur.Ports)
	for _, s := range add {
		if !hasSpec(want, s) {
			want = append(want, s)
		}
	}
	res, err := m.cl.SetPublicPorts(ctx, w.ID.String(), want)
	if err != nil {
		return mcp.Result{}, err
	}
	return portsResult(fmt.Sprintf("Published on container %q:\n%s\n%s", w.Name, portsLines(res), portsWarning), res), nil
}

func (e mcpEnv) unpublishPorts(ctx context.Context, call mcp.Call) (mcp.Result, error) {
	m, w, in, err := e.portsTarget(ctx, call)
	if err != nil {
		return mcp.Result{}, err
	}
	drop, err := mcpPortSpecs(in["ports"])
	if err != nil {
		return mcp.Result{}, err
	}
	cur, err := m.cl.ListPublicPorts(ctx, w.ID.String())
	if err != nil {
		return mcp.Result{}, err
	}
	have := specsOfPorts(cur.Ports)
	keep := make([]api.PublicPortSpec, 0, len(have))
	for _, s := range drop {
		if !hasSpec(have, s) {
			return mcp.Result{}, fmt.Errorf("%s is not published on container %q", portLabel(s.Protocol, s.Port), w.Name)
		}
	}
	for _, s := range have {
		if !hasSpec(drop, s) {
			keep = append(keep, s)
		}
	}
	res, err := m.cl.SetPublicPorts(ctx, w.ID.String(), keep)
	if err != nil {
		return mcp.Result{}, err
	}
	return portsResult(fmt.Sprintf("Removed. Publishing a port again gives it a different public number.\n%s", portsLines(res)), res), nil
}

// portTools : outils MCP des ports publics.
func (e mcpEnv) portTools() []mcp.Tool {
	target := `"workload":{"type":"string","description":"Container ID or name"},` + projectProp
	ports := `,"ports":{"type":"array","items":{"type":"string"},"description":"Container ports, [tcp|udp:]port (TCP by default), e.g. [\"udp:27015\", \"9000\"]"}`
	return []mcp.Tool{
		{Name: "list_public_ports", Description: "Public TCP/UDP ports of a container: protocol, container port and public address (host:port), with the container and project limits.",
			InputSchema: schema(target, "workload"), Annotations: readOnly("List public ports"), Handler: e.listPublicPorts},
		{Name: "publish_ports", Title: "Open container ports to the Internet",
			Description: "Open TCP or UDP ports of a container to the whole Internet (game server, MQTT, SIP, gRPC…), for clients that do not speak HTTP. " +
				"The platform assigns the public port (31000-32767); it stays the same as long as the port is published. No encryption is added; the container sees the client's real IP. " +
				"Not for a cron container, nor for the main port of a web container (already served over https). At most 5 per container and 10 per project. " +
				"Enabled on request per organization: if refused, the user must contact Bisorun support. Ports already published are kept.",
			InputSchema: schema(target+ports, "workload", "ports"),
			Annotations: mcp.Annotations{Title: "Publish ports", IdempotentHint: true, OpenWorldHint: true}, Handler: e.publishPorts},
		{Name: "unpublish_ports", Title: "Close public ports",
			Description: "Stop publishing TCP or UDP ports of a container: their public addresses stop answering within seconds. Publishing again later gives a different public number.",
			InputSchema: schema(target+ports, "workload", "ports"),
			Annotations: mcp.Annotations{Title: "Unpublish ports", DestructiveHint: true, IdempotentHint: true, OpenWorldHint: true}, Handler: e.unpublishPorts},
	}
}
