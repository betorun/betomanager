package router

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/iam"
)

// TestRoutes_PermissionPlanes (ADR 0021) : une route /admin demande une
// permission de l'exploitant, une route client une permission client ; aucune
// route n'utilise un ancien nom déprécié.
func TestRoutes_PermissionPlanes(t *testing.T) {
	documentedAPI(t)
	var problems []string
	walkRoutes(AllGroups, func(full string, r *Route, _ bool) {
		if r.Access.kind != accessPermission || r.Access.permission == "" {
			return
		}
		p := r.Access.permission
		info, ok := iam.Info(p)
		key := r.Method + " " + full
		switch {
		case !ok:
			problems = append(problems, fmt.Sprintf("%s : permission inconnue %s", key, p))
		case info.Deprecated:
			problems = append(problems, fmt.Sprintf("%s : ancien nom %s (remplacé par %v)", key, p, iam.Replacements(p)))
		case isAdmin(full) && !info.PlatformOnly:
			problems = append(problems, fmt.Sprintf("%s : route de l'exploitant sur une permission client %s", key, p))
		case !isAdmin(full) && info.PlatformOnly:
			problems = append(problems, fmt.Sprintf("%s : route client sur une permission de l'exploitant %s", key, p))
		}
	})
	require.Empty(t, problems, "\n"+strings.Join(problems, "\n"))
}
