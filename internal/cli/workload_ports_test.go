package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/cli/api"
)

func TestParsePublishSpec(t *testing.T) {
	for raw, want := range map[string]api.PublicPortSpec{
		"9000":      {Protocol: "tcp", Port: 9000},
		"tcp:1883":  {Protocol: "tcp", Port: 1883},
		"UDP:27015": {Protocol: "udp", Port: 27015},
		"27015/udp": {Protocol: "udp", Port: 27015},
		" udp:1 ":   {Protocol: "udp", Port: 1},
		"udp:65535": {Protocol: "udp", Port: 65535},
	} {
		got, err := parsePublishSpec(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, want, got, raw)
	}
	for _, bad := range []string{"", "0", "65536", "sctp:80", "udp:", "udp:abc", "tcp:-1"} {
		_, err := parsePublishSpec(bad)
		assert.Error(t, err, bad)
	}
}

// fakePortsAPI : conteneurs et ports publics en mémoire.
type fakePortsAPI struct {
	mu      sync.Mutex
	enabled bool
	ports   []api.PublicPortView
	next    int
	puts    int
	created map[string]any
}

func (f *fakePortsAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := strings.TrimPrefix(r.URL.Path, "/kmanager/v1")
	resp := func() api.PublicPortsResponse {
		used := len(f.ports)
		return api.PublicPortsResponse{Ports: f.ports, Host: "ports.apps.test", Enabled: f.enabled, MaxPerWorkload: 5, ProjectMax: 10, ProjectUsed: used}
	}
	switch {
	case p == "/workloads" && r.Method == http.MethodGet:
		fmt.Fprintf(w, `[{"ID":%q,"Name":"game","Status":"RUNNING"}]`, tWorkload)
	case p == "/workloads" && r.Method == http.MethodPost:
		_ = json.NewDecoder(r.Body).Decode(&f.created)
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprintf(w, `{"workload_id":%q,"status":"STARTING"}`, tWorkload)
	case p == "/workloads/"+tWorkload && r.Method == http.MethodGet:
		fmt.Fprintf(w, `{"ID":%q,"Name":"game","Status":"RUNNING"}`, tWorkload)
	case p == "/workloads/"+tWorkload+"/public-ports" && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(resp())
	case p == "/workloads/"+tWorkload+"/public-ports" && r.Method == http.MethodPut:
		f.puts++
		var body struct{ Ports []api.PublicPortSpec }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if !f.enabled && len(body.Ports) > len(f.ports) {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"code":"PUBLIC_PORTS_NOT_ENABLED","error":"public ports are enabled on request"}`)
			return
		}
		kept := []api.PublicPortView{}
		for _, s := range body.Ports {
			found := false
			for _, old := range f.ports {
				if old.Protocol == s.Protocol && old.ContainerPort == s.Port {
					kept, found = append(kept, old), true
				}
			}
			if !found {
				f.next++
				n := 31000 + f.next
				kept = append(kept, api.PublicPortView{Protocol: s.Protocol, ContainerPort: s.Port, PublicPort: n, Address: fmt.Sprintf("ports.apps.test:%d", n)})
			}
		}
		f.ports = kept
		_ = json.NewEncoder(w).Encode(resp())
	default:
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, `{"error":"not found %s %s"}`, r.Method, p)
	}
}

func portsCLI(t *testing.T, f *fakePortsAPI) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv("BETORUN_CONFIG_DIR", t.TempDir())
	t.Setenv("BETORUN_LANG", "fr")
	t.Setenv("BETORUN_TOKEN", "ci-token")
	t.Setenv("BETORUN_API_URL", srv.URL+"/kmanager/v1")
	t.Setenv("BETORUN_PROJECT", projectID)
}

func TestWorkloadPorts(t *testing.T) {
	f := &fakePortsAPI{}
	portsCLI(t, f)

	out, err := run(t, "workloads", "ports", "list", "game")
	require.NoError(t, err)
	assert.Contains(t, out, "sur demande", "organisation non autorisée")

	_, err = run(t, "workloads", "ports", "publish", "game", "udp:27015")
	require.Error(t, err, "refus de l'API remonté")

	f.enabled = true
	out, err = run(t, "workloads", "ports", "publish", "game", "udp:27015", "9000")
	require.NoError(t, err, out)
	assert.Contains(t, out, "UDP 27015 publié : ports.apps.test:31001")
	assert.Contains(t, out, "TCP 9000 publié : ports.apps.test:31002")
	assert.Contains(t, out, "ouvert à tout Internet")

	// Un port déjà publié garde son numéro ; seul le nouveau s'affiche.
	out, err = run(t, "workloads", "ports", "publish", "game", "9000", "tcp:1883")
	require.NoError(t, err, out)
	assert.NotContains(t, out, "TCP 9000 publié")
	assert.Contains(t, out, "TCP 9000 était déjà publié : ports.apps.test:31002")
	assert.Contains(t, out, "TCP 1883 publié : ports.apps.test:31003")
	require.Len(t, f.ports, 3)
	assert.Equal(t, 31002, f.ports[1].PublicPort)

	out, err = run(t, "workloads", "ports", "list", "game")
	require.NoError(t, err)
	assert.Contains(t, out, "ports.apps.test:31001")
	assert.Contains(t, out, "3 / 5 ports sur ce conteneur, 3 / 10 dans le projet.")

	out, err = run(t, "workloads", "ports", "list", "game", "--json")
	require.NoError(t, err)
	var listed api.PublicPortsResponse
	require.NoError(t, json.Unmarshal([]byte(out), &listed), out)
	assert.Len(t, listed.Ports, 3)

	puts := f.puts
	_, err = run(t, "workloads", "ports", "unpublish", "game", "udp:9999")
	assert.Contains(t, describe(err), "UDP 9999 n'est pas publié")
	assert.Equal(t, puts, f.puts, "rien envoyé pour un port inconnu")

	out, err = run(t, "workloads", "ports", "unpublish", "game", "27015/udp")
	require.NoError(t, err, out)
	assert.Contains(t, out, "UDP 27015 n'est plus publié.")
	require.Len(t, f.ports, 2)
	assert.Equal(t, "tcp", f.ports[0].Protocol)

	_, err = run(t, "workloads", "ports", "publish", "game", "udp:abc")
	assert.Contains(t, describe(err), "invalide")
}

func TestDeployPublish(t *testing.T) {
	f := &fakePortsAPI{enabled: true}
	portsCLI(t, f)

	_, err := run(t, "workloads", "deploy", "-n", "nightly", "-i", "busybox:1", "--kind", "cron", "--schedule", "0 2 * * *", "--publish", "9000")
	assert.Contains(t, describe(err), "cron")
	assert.Nil(t, f.created, "rien créé")

	out, err := run(t, "workloads", "deploy", "-n", "game", "-i", "acme/game:1", "--kind", "worker", "--publish", "udp:27015", "--no-wait")
	require.NoError(t, err, out)
	assert.Equal(t, "game", f.created["name"])
	assert.Contains(t, out, "UDP 27015 publié : ports.apps.test:31001")

	// Refus de la publication : le conteneur reste créé, la commande échoue.
	f.enabled, f.ports, f.created = false, nil, nil
	out, err = run(t, "workloads", "deploy", "-n", "game", "-i", "acme/game:1", "--kind", "worker", "--publish", "udp:27015", "--no-wait")
	require.Error(t, err)
	assert.NotNil(t, f.created, "conteneur créé malgré le refus")
	assert.Contains(t, out+describe(err), "ports publish game")
}

func TestMCPPorts(t *testing.T) {
	f := &fakePortsAPI{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	e := addonEnv(t, &fakeAddonAPI{})
	e.settings = func() (settingsLike, error) { return settingsLike{APIURL: srv.URL}, nil }

	res := callTool(t, e, "list_public_ports", fmt.Sprintf(`{"workload":"game","project":%q}`, tProject))
	require.False(t, res.IsError, res.Text)
	assert.Contains(t, res.Text, "enabled on request")

	f.enabled = true
	res = callTool(t, e, "publish_ports", fmt.Sprintf(`{"workload":"game","project":%q,"ports":["udp:27015","9000"]}`, tProject))
	require.False(t, res.IsError, res.Text)
	assert.Contains(t, res.Text, "UDP 27015 -> ports.apps.test:31001")
	assert.Contains(t, res.Text, "open to the whole Internet")

	res = callTool(t, e, "unpublish_ports", fmt.Sprintf(`{"workload":"game","project":%q,"ports":"udp:27015"}`, tProject))
	require.False(t, res.IsError, res.Text)
	require.Len(t, f.ports, 1)
	assert.Equal(t, 9000, f.ports[0].ContainerPort)

	res = callTool(t, e, "publish_ports", fmt.Sprintf(`{"workload":"game","project":%q,"ports":["sctp:1"]}`, tProject))
	assert.True(t, res.IsError)
	res = callTool(t, e, "unpublish_ports", fmt.Sprintf(`{"workload":"game","project":%q,"ports":["udp:1"]}`, tProject))
	assert.True(t, res.IsError)
}
