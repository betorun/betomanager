package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	addonsDomain "github.com/thekrauss/kubemanager/internal/modules/addons/domain"
	"github.com/thekrauss/kubemanager/internal/modules/apps/domain"
	dauth "github.com/thekrauss/kubemanager/internal/modules/auth/domain"
	"github.com/thekrauss/kubemanager/internal/modules/utils"
)

type fakeProjects struct{ status string }

func (f fakeProjects) GetProjectByID(_ context.Context, id string) (*dauth.Project, error) {
	return &dauth.Project{ID: uuid.MustParse(id), Status: f.status}, nil
}

type fakeRepo struct {
	apps    map[uuid.UUID]domain.App
	failAdd bool
}

func (r *fakeRepo) Create(_ context.Context, a *domain.App) error {
	if r.failAdd {
		return errors.New("db down")
	}
	r.apps[a.ID] = *a
	return nil
}
func (r *fakeRepo) List(_ context.Context, p uuid.UUID) ([]domain.App, error) {
	var out []domain.App
	for _, a := range r.apps {
		if a.ProjectID == p {
			out = append(out, a)
		}
	}
	return out, nil
}
func (r *fakeRepo) Get(_ context.Context, p, id uuid.UUID) (*domain.App, error) {
	a, ok := r.apps[id]
	if !ok || a.ProjectID != p {
		return nil, domain.ErrNotFound
	}
	return &a, nil
}
func (r *fakeRepo) Count(ctx context.Context, p uuid.UUID) (int64, error) {
	l, _ := r.List(ctx, p)
	return int64(len(l)), nil
}
func (r *fakeRepo) Delete(_ context.Context, id uuid.UUID) error { delete(r.apps, id); return nil }

type fakeWorkloads struct {
	// room : place libre (nil : illimitée).
	room     *domain.Footprint
	deployed map[uuid.UUID]Container
	names    map[string]bool
	failKind string
	deleted  []uuid.UUID
}

func (w *fakeWorkloads) Deploy(_ context.Context, c Container) (uuid.UUID, error) {
	if c.Kind == w.failKind {
		return uuid.Nil, errors.New("quota exceeded")
	}
	id := uuid.New()
	w.deployed[id] = c
	w.names[c.Name] = true
	return id, nil
}
func (w *fakeWorkloads) Delete(_ context.Context, id uuid.UUID) error {
	w.deleted = append(w.deleted, id)
	delete(w.names, w.deployed[id].Name)
	delete(w.deployed, id)
	return nil
}
func (w *fakeWorkloads) States(_ context.Context, _ uuid.UUID) (map[uuid.UUID]ContainerState, error) {
	out := map[uuid.UUID]ContainerState{}
	for id, c := range w.deployed {
		st := ContainerState{Name: c.Name, Status: "RUNNING"}
		if c.Kind == "web" {
			st.URL = "https://" + c.Name + ".apps.example"
		}
		out[id] = st
	}
	return out, nil
}
func (w *fakeWorkloads) Secret(_ context.Context, id uuid.UUID, name string) (string, error) {
	return w.deployed[id].Secrets[name], nil
}
func (w *fakeWorkloads) Room(context.Context, uuid.UUID) (domain.Footprint, error) {
	if w.room == nil {
		return domain.Footprint{CPUm: 1 << 40, MemoryMi: 1 << 40, StorageMi: 1 << 40}, nil
	}
	return *w.room, nil
}
func (w *fakeWorkloads) PublicURL(_ context.Context, _ uuid.UUID, name string) (string, error) {
	return "https://" + name + ".apps.example", nil
}
func (w *fakeWorkloads) NameTaken(_ context.Context, _ uuid.UUID, n string) (bool, error) {
	return w.names[n], nil
}

type fakeDatabases struct {
	created map[uuid.UUID]DatabaseSpec
	deleted []string
	// managedDeleted : bases gérées supprimées (Delete avec managed).
	managedDeleted []string
}

func (d *fakeDatabases) Create(_ context.Context, s DatabaseSpec) (*Database, error) {
	id := uuid.New()
	d.created[id] = s
	db := &Database{ID: id, Password: "pw-" + s.Name}
	if s.Template == "postgresql" {
		db.Host, db.Managed = "db-"+s.Name+"-rw", true
	}
	return db, nil
}
func (d *fakeDatabases) Delete(_ context.Context, _ uuid.UUID, id uuid.UUID, owner string, managed bool) error {
	if d.created[id].ManagedBy != owner {
		return errors.New("wrong owner")
	}
	if managed != (d.created[id].Template == "postgresql") {
		return errors.New("wrong module")
	}
	if managed {
		d.managedDeleted = append(d.managedDeleted, d.created[id].Name)
	}
	d.deleted = append(d.deleted, d.created[id].Name)
	delete(d.created, id)
	return nil
}
func (d *fakeDatabases) States(_ context.Context, _ uuid.UUID) (map[uuid.UUID]ContainerState, error) {
	out := map[uuid.UUID]ContainerState{}
	for id, s := range d.created {
		if s.Template == "postgresql" {
			out[id] = ContainerState{Name: s.Name, Status: "STARTING"}
		}
	}
	return out, nil
}

func newTestService() (*Service, *fakeRepo, *fakeWorkloads, *fakeDatabases) {
	r := &fakeRepo{apps: map[uuid.UUID]domain.App{}}
	w := &fakeWorkloads{deployed: map[uuid.UUID]Container{}, names: map[string]bool{}}
	d := &fakeDatabases{created: map[uuid.UUID]DatabaseSpec{}}
	return &Service{Repo: r, Projects: fakeProjects{status: utils.ProjectStatusReady}, Workloads: w, Databases: d}, r, w, d
}

func TestCreateWordPress(t *testing.T) {
	s, repo, w, d := newTestService()
	p := uuid.New()
	v, err := s.Create(context.Background(), p, domain.CreateAppRequest{Template: "wordpress", Name: "blog"}, "user:1")
	require.NoError(t, err)
	assert.Equal(t, "7.1", v.Version)
	assert.Equal(t, "small", v.Size)
	assert.Equal(t, "2Gi", v.Disk)
	require.Len(t, repo.apps, 1)
	owner := "app/wordpress/" + v.ID

	require.Len(t, d.created, 1)
	for _, spec := range d.created {
		assert.Equal(t, "blog-db", spec.Name)
		assert.Equal(t, "mariadb", spec.Template)
		assert.Equal(t, "1Gi", spec.Disk, "base 1 Gi par défaut : trois applications dans 10 Gi")
		assert.Equal(t, owner, spec.ManagedBy)
	}

	var web, cron Container
	for _, c := range w.deployed {
		assert.Equal(t, owner, c.ManagedBy, c.Name)
		switch c.Kind {
		case "web":
			web = c
		case "cron":
			cron = c
		}
	}
	assert.Equal(t, "blog", web.Name)
	assert.True(t, strings.HasPrefix(web.Image, "ghcr.io/betorun/wordpress:7.1."))
	assert.Equal(t, 8080, web.Port)
	assert.Equal(t, int64(33), web.RunAsUser)
	assert.Equal(t, "/var/www/html", web.DiskPath)
	assert.Equal(t, "2Gi", web.Disk)
	assert.Equal(t, "/_bisorun/health", web.HealthPath)
	assert.Equal(t, []string{"blog-db:3306"}, web.WaitFor)
	assert.Equal(t, "blog-db:3306", web.Env["WORDPRESS_DB_HOST"])
	assert.Equal(t, "app", web.Env["WORDPRESS_DB_USER"])
	assert.Contains(t, web.Env["WORDPRESS_CONFIG_EXTRA"], "DISABLE_WP_CRON")
	// Secrets : jamais en variable claire, clés de salage distinctes.
	assert.Equal(t, "pw-blog-db", web.Secrets["WORDPRESS_DB_PASSWORD"])
	assert.NotContains(t, web.Env, "WORDPRESS_DB_PASSWORD")
	seen := map[string]bool{}
	for _, k := range []string{"WORDPRESS_AUTH_KEY", "WORDPRESS_NONCE_SALT", "WORDPRESS_LOGGED_IN_KEY"} {
		assert.Len(t, web.Secrets[k], 64, k)
		assert.False(t, seen[web.Secrets[k]], "clé réutilisée")
		seen[web.Secrets[k]] = true
	}

	assert.Equal(t, "blog-cron", cron.Name)
	assert.Equal(t, "*/5 * * * *", cron.Schedule)
	assert.Contains(t, strings.Join(cron.Command, " "), "http://blog/wp-cron.php")
	assert.Empty(t, cron.Disk, "le cron ne monte pas le disque")
	assert.Equal(t, []string{"blog:80"}, cron.WaitFor, "le cron attend le site")

	got, err := s.Get(context.Background(), p, uuid.MustParse(v.ID))
	require.NoError(t, err)
	assert.Equal(t, "RUNNING", got.Status)
	assert.Equal(t, "https://blog.apps.example", got.URL)
	assert.Len(t, got.Parts, 3)
}

func TestCreateRejects(t *testing.T) {
	s, _, w, _ := newTestService()
	p := uuid.New()
	ctx := context.Background()
	cases := map[string]struct {
		in  domain.CreateAppRequest
		err error
	}{
		"modèle":  {domain.CreateAppRequest{Template: "joomla", Name: "blog"}, domain.ErrUnknownTemplate},
		"nom":     {domain.CreateAppRequest{Template: "wordpress", Name: "Blog"}, domain.ErrInvalidName},
		"long":    {domain.CreateAppRequest{Template: "wordpress", Name: "a-very-long-application-nam"}, domain.ErrInvalidName},
		"version": {domain.CreateAppRequest{Template: "wordpress", Name: "blog", Version: "5.0"}, domain.ErrInvalidVersion},
		"taille":  {domain.CreateAppRequest{Template: "wordpress", Name: "blog", Size: "mini"}, domain.ErrInvalidSize},
		"disque":  {domain.CreateAppRequest{Template: "wordpress", Name: "blog", Disk: "1Gi"}, domain.ErrInvalidDisk},
	}
	for name, c := range cases {
		_, err := s.Create(ctx, p, c.in, "u")
		assert.ErrorIs(t, err, c.err, name)
	}
	// Une variante déjà prise (blog-db) bloque aussi.
	w.names["blog-db"] = true
	_, err := s.Create(ctx, p, domain.CreateAppRequest{Template: "wordpress", Name: "blog"}, "u")
	assert.ErrorIs(t, err, domain.ErrNameTaken)
}

func TestCreateLimit(t *testing.T) {
	s, _, _, _ := newTestService()
	p := uuid.New()
	for _, n := range []string{"one", "two", "three"} {
		_, err := s.Create(context.Background(), p, domain.CreateAppRequest{Template: "wordpress", Name: n}, "u")
		require.NoError(t, err)
	}
	_, err := s.Create(context.Background(), p, domain.CreateAppRequest{Template: "wordpress", Name: "four"}, "u")
	assert.ErrorIs(t, err, domain.ErrLimitReached)
}

func TestCreateRollsBack(t *testing.T) {
	for _, step := range []string{"web", "cron", "register"} {
		s, repo, w, d := newTestService()
		if step == "register" {
			repo.failAdd = true
		} else {
			w.failKind = step
		}
		_, err := s.Create(context.Background(), uuid.New(), domain.CreateAppRequest{Template: "wordpress", Name: "blog"}, "u")
		require.Error(t, err, step)
		assert.Empty(t, d.created, "%s : base supprimée", step)
		assert.Empty(t, w.deployed, "%s : conteneurs supprimés", step)
		assert.Empty(t, repo.apps, step)
	}
}

func TestDelete(t *testing.T) {
	s, repo, w, d := newTestService()
	p := uuid.New()
	v, err := s.Create(context.Background(), p, domain.CreateAppRequest{Template: "wordpress", Name: "blog"}, "u")
	require.NoError(t, err)
	require.NoError(t, s.Delete(context.Background(), p, uuid.MustParse(v.ID)))
	assert.Empty(t, repo.apps)
	assert.Empty(t, w.deployed)
	assert.Len(t, w.deleted, 2)
	assert.Equal(t, []string{"blog-db"}, d.deleted)
	// Autre projet : introuvable.
	assert.ErrorIs(t, s.Delete(context.Background(), uuid.New(), uuid.MustParse(v.ID)), domain.ErrNotFound)
}

func TestUnavailable(t *testing.T) {
	s := &Service{}
	_, err := s.Create(context.Background(), uuid.New(), domain.CreateAppRequest{Template: "wordpress", Name: "blog"}, "u")
	assert.ErrorIs(t, err, domain.ErrUnavailable)
}

func TestSetupLink(t *testing.T) {
	s, _, w, _ := newTestService()
	p := uuid.New()
	v, err := s.Create(context.Background(), p, domain.CreateAppRequest{Template: "wordpress", Name: "blog"}, "u")
	require.NoError(t, err)
	link, err := s.SetupLink(context.Background(), p, uuid.MustParse(v.ID))
	require.NoError(t, err)
	var token string
	for _, c := range w.deployed {
		if c.Kind == "web" {
			token = c.Secrets["BISORUN_SETUP_TOKEN"]
			assert.NotContains(t, c.Env, "BISORUN_SETUP_TOKEN", "jeton en variable secrète seulement")
		}
	}
	assert.Len(t, token, 64)
	assert.Equal(t, "https://blog.apps.example/wp-admin/install.php?bisorun_setup="+token, link.URL)
	_, err = s.SetupLink(context.Background(), uuid.New(), uuid.MustParse(v.ID))
	assert.ErrorIs(t, err, domain.ErrNotFound)
}

func TestCreateDolibarr(t *testing.T) {
	s, _, w, _ := newTestService()
	v, err := s.Create(context.Background(), uuid.New(), domain.CreateAppRequest{Template: "dolibarr", Name: "gestion"}, "user:1")
	require.NoError(t, err)
	assert.Equal(t, "23.0", v.Version)

	var web, cron Container
	for _, c := range w.deployed {
		switch c.Kind {
		case "web":
			web = c
		case "cron":
			cron = c
		}
	}
	assert.Equal(t, "/var/www/documents", web.DiskPath)
	assert.Equal(t, int64(33), web.RunAsUser)
	assert.Equal(t, "gestion-db", web.Env["DOLI_DB_HOST"])
	assert.Equal(t, "3306", web.Env["DOLI_DB_PORT"])
	assert.Equal(t, "pw-gestion-db", web.Secrets["DOLI_DB_PASSWORD"])
	for _, k := range []string{"DOLI_INSTANCE_UNIQUE_ID", "BISORUN_SETUP_TOKEN", "BISORUN_CRON_TOKEN"} {
		assert.Len(t, web.Secrets[k], 64, k)
		assert.NotContains(t, web.Env, k)
	}

	// Le cron reçoit sa seule clé, la même que le site, jamais dans la commande.
	assert.Equal(t, map[string]string{"BISORUN_CRON_TOKEN": web.Secrets["BISORUN_CRON_TOKEN"]}, cron.Secrets)
	cmd := strings.Join(cron.Command, " ")
	assert.Contains(t, cmd, "http://gestion/_bisorun/cron")
	assert.Contains(t, cmd, "$BISORUN_CRON_TOKEN")
	assert.NotContains(t, cmd, web.Secrets["BISORUN_CRON_TOKEN"])
	assert.Empty(t, cron.Env)
}

// Le cron de WordPress n'a besoin d'aucun secret.
func TestWordPressCronHasNoSecret(t *testing.T) {
	s, _, w, _ := newTestService()
	_, err := s.Create(context.Background(), uuid.New(), domain.CreateAppRequest{Template: "wordpress", Name: "blog"}, "u")
	require.NoError(t, err)
	for _, c := range w.deployed {
		if c.Kind == "cron" {
			assert.Nil(t, c.Secrets)
		}
	}
}

// withOdoo : Odoo ouvert le temps d'un essai (hors catalogue tant que son
// image n'est pas publiée).
func withOdoo(t *testing.T) {
	t.Helper()
	if _, ok := domain.TemplateByID("odoo"); ok {
		return
	}
	saved := domain.Catalog
	o := domain.Odoo
	o.Versions = []domain.Version{{ID: "20.0", Image: "ghcr.io/betorun/odoo:test"}}
	domain.Catalog = append(append([]domain.Template{}, saved...), o)
	t.Cleanup(func() { domain.Catalog = saved })
}

func TestCreateOdooUsesManagedPostgres(t *testing.T) {
	withOdoo(t)
	s, repo, w, d := newTestService()
	p := uuid.New()
	v, err := s.Create(context.Background(), p, domain.CreateAppRequest{Template: "odoo", Name: "erp"}, "user:1")
	require.NoError(t, err)

	require.Len(t, d.created, 1)
	for _, spec := range d.created {
		assert.Equal(t, "postgresql", spec.Template)
		assert.Equal(t, "erp-db", spec.Name)
		assert.Equal(t, "2Gi", spec.Disk)
		assert.Contains(t, spec.ManagedBy, "app/odoo/")
	}
	require.Len(t, w.deployed, 1, "pas de cron pour Odoo")
	var web Container
	for _, c := range w.deployed {
		web = c
	}
	assert.Equal(t, "db-erp-db-rw", web.Env["HOST"])
	assert.Equal(t, "5432", web.Env["PORT"])
	assert.Equal(t, "app", web.Env["USER"])
	assert.Equal(t, "pw-erp-db", web.Secrets["PASSWORD"])
	assert.Len(t, web.Secrets["BISORUN_SETUP_TOKEN"], 64)
	assert.Equal(t, []string{"db-erp-db-rw:5432"}, web.WaitFor)
	assert.Equal(t, int64(100), web.RunAsUser)
	assert.Equal(t, "/var/lib/odoo", web.DiskPath)
	assert.Equal(t, 600, web.StartupTimeout)
	app := repo.apps[uuid.MustParse(v.ID)]
	assert.Nil(t, app.AddonID, "pas un service du catalogue")
	require.NotNil(t, app.DatabaseID)

	// La base gérée : état lu par son identifiant.
	got, err := s.Get(context.Background(), p, uuid.MustParse(v.ID))
	require.NoError(t, err)
	var db domain.Part
	for _, part := range got.Parts {
		if part.Role == "database" {
			db = part
		}
	}
	assert.Equal(t, "STARTING", db.Status)

	require.NoError(t, s.Delete(context.Background(), p, uuid.MustParse(v.ID)))
	assert.Equal(t, []string{"erp-db"}, d.managedDeleted)
	assert.Empty(t, repo.apps)
}

func TestOdooInCatalog(t *testing.T) {
	o, ok := domain.TemplateByID("odoo")
	require.True(t, ok)
	v, _ := o.Version("")
	assert.Equal(t, domain.OdooImage, v.Image)
	assert.True(t, o.Database.Managed())
}

func TestCreateChatwoot(t *testing.T) {
	saved := domain.Catalog
	c := domain.Chatwoot
	c.Versions = []domain.Version{{ID: "4.20", Image: "ghcr.io/betorun/chatwoot:test"}}
	domain.Catalog = append(append([]domain.Template{}, saved...), c)
	t.Cleanup(func() { domain.Catalog = saved })

	s, repo, w, d := newTestService()
	p := uuid.New()
	v, err := s.Create(context.Background(), p, domain.CreateAppRequest{Template: "chatwoot", Name: "support"}, "user:1")
	require.NoError(t, err)

	var pg, kv DatabaseSpec
	for _, spec := range d.created {
		switch spec.Template {
		case "postgresql":
			pg = spec
		case "redis":
			kv = spec
		}
	}
	assert.Equal(t, "support-db", pg.Name)
	assert.Equal(t, []string{"vector", "pg_trgm", "pgcrypto", "pg_stat_statements"}, pg.Extensions)
	assert.Equal(t, "support-kv", kv.Name)
	assert.Equal(t, "1Gi", kv.Disk)

	require.Len(t, w.deployed, 1, "Rails et Sidekiq dans un seul conteneur")
	var web Container
	for _, c := range w.deployed {
		web = c
	}
	assert.Equal(t, "db-support-db-rw", web.Env["POSTGRES_HOST"])
	assert.Equal(t, "redis://support-kv:6379", web.Env["REDIS_URL"])
	assert.Equal(t, "https://support.apps.example", web.Env["FRONTEND_URL"])
	assert.Equal(t, "pw-support-kv", web.Secrets["REDIS_PASSWORD"])
	assert.Equal(t, "pw-support-db", web.Secrets["POSTGRES_PASSWORD"])
	assert.Len(t, web.Secrets["SECRET_KEY_BASE"], 64)
	assert.ElementsMatch(t, []string{"db-support-db-rw:5432", "support-kv:6379"}, web.WaitFor)
	for k := range web.Secrets {
		assert.NotContains(t, web.Env, k)
	}

	app := repo.apps[uuid.MustParse(v.ID)]
	require.NotNil(t, app.DatabaseID)
	require.NotNil(t, app.CacheAddonID)
	roles := []string{}
	for _, part := range v.Parts {
		roles = append(roles, part.Role)
	}
	assert.Equal(t, []string{"web", "database", "cache"}, roles)

	require.NoError(t, s.Delete(context.Background(), p, uuid.MustParse(v.ID)))
	assert.ElementsMatch(t, []string{"support-db", "support-kv"}, d.deleted)
}

func TestCreateChatwootRollsBackCache(t *testing.T) {
	saved := domain.Catalog
	c := domain.Chatwoot
	c.Versions = []domain.Version{{ID: "4.20", Image: "ghcr.io/betorun/chatwoot:test"}}
	domain.Catalog = append(append([]domain.Template{}, saved...), c)
	t.Cleanup(func() { domain.Catalog = saved })

	s, repo, w, d := newTestService()
	w.failKind = "web"
	_, err := s.Create(context.Background(), uuid.New(), domain.CreateAppRequest{Template: "chatwoot", Name: "support"}, "user:1")
	require.Error(t, err)
	assert.Empty(t, d.created, "base et Valkey défaits")
	assert.Empty(t, repo.apps)
}

func TestCreateKeycloak(t *testing.T) {
	saved := domain.Catalog
	k := domain.Keycloak
	k.Versions = []domain.Version{{ID: "26.8", Image: "ghcr.io/betorun/keycloak:test"}}
	domain.Catalog = append(append([]domain.Template{}, saved...), k)
	t.Cleanup(func() { domain.Catalog = saved })

	s, repo, w, d := newTestService()
	p := uuid.New()
	v, err := s.Create(context.Background(), p, domain.CreateAppRequest{Template: "keycloak", Name: "auth"}, "user:1")
	require.NoError(t, err)

	var pg DatabaseSpec
	for _, spec := range d.created {
		if spec.Template == "postgresql" {
			pg = spec
		}
	}
	assert.Equal(t, "auth-db", pg.Name)
	assert.Empty(t, pg.Extensions)

	require.Len(t, w.deployed, 1, "un seul conteneur, sans cron")
	var web Container
	for _, c := range w.deployed {
		web = c
	}
	assert.Equal(t, "db-auth-db-rw", web.Env["KC_DB_URL_HOST"])
	assert.Equal(t, "5432", web.Env["KC_DB_URL_PORT"])
	assert.Equal(t, "app", web.Env["KC_DB_URL_DATABASE"])
	assert.Equal(t, "app", web.Env["KC_DB_USERNAME"])
	assert.Equal(t, "pw-auth-db", web.Secrets["KC_DB_PASSWORD"])
	assert.Len(t, web.Secrets["BISORUN_SETUP_TOKEN"], 64)
	for k := range web.Secrets {
		assert.NotContains(t, web.Env, k, "secret hors des variables en clair")
	}
	assert.Equal(t, []string{"db-auth-db-rw:5432"}, web.WaitFor)
	assert.Equal(t, int64(1000), web.RunAsUser)
	assert.Equal(t, "/opt/keycloak/data", web.DiskPath)
	assert.Equal(t, "/realms/master", web.HealthPath)
	assert.Equal(t, 600, web.StartupTimeout)

	app := repo.apps[uuid.MustParse(v.ID)]
	require.NotNil(t, app.DatabaseID)
	assert.Nil(t, app.CacheAddonID)

	require.NoError(t, s.Delete(context.Background(), p, uuid.MustParse(v.ID)))
	assert.Equal(t, []string{"auth-db"}, d.managedDeleted)
	assert.Empty(t, repo.apps)
}

func TestKeycloakTemplate(t *testing.T) {
	k := domain.Keycloak
	assert.True(t, k.Database.Managed())
	assert.Equal(t, "26.8", k.Recommended)
	sz, ok := k.Size("")
	require.True(t, ok)
	assert.Equal(t, "1Gi", sz.Memory, "Java : 1 Gi au moins")
	assert.Equal(t, "/realms/master/bisorun-setup?bisorun_setup=", k.SetupPath)
}

func TestKeycloakInCatalog(t *testing.T) {
	k, ok := domain.TemplateByID("keycloak")
	require.True(t, ok)
	v, _ := k.Version("")
	assert.Equal(t, domain.KeycloakImage, v.Image)
	assert.NotEmpty(t, v.Image)
}

func TestUptimeKumaTemplate(t *testing.T) {
	k := domain.UptimeKuma
	assert.Equal(t, "mariadb", k.Database.Template)
	assert.False(t, k.Database.Managed())
	assert.Equal(t, "/?bisorun_setup=", k.SetupPath)
	assert.Equal(t, "/_bisorun/health", k.HealthPath)
	assert.EqualValues(t, 1000, k.RunAsUser)
	env, secrets := k.Wire(domain.Wiring{DatabaseHost: "suivi-db:3306", DatabaseUser: "app", DatabaseName: "app",
		DatabasePassword: "pw", Generated: map[string]string{"BISORUN_SETUP_TOKEN": "jeton"}})
	assert.Equal(t, "suivi-db", env["UPTIME_KUMA_DB_HOSTNAME"])
	assert.Equal(t, "3306", env["UPTIME_KUMA_DB_PORT"])
	assert.Equal(t, "app", env["UPTIME_KUMA_DB_NAME"])
	assert.Equal(t, "app", env["UPTIME_KUMA_DB_USERNAME"])
	assert.Equal(t, "pw", secrets["UPTIME_KUMA_DB_PASSWORD"])
	assert.Equal(t, "jeton", secrets["BISORUN_SETUP_TOKEN"])
	for k := range env {
		assert.NotContains(t, k, "PASSWORD", "mot de passe hors des variables en clair")
	}
}

func TestUptimeKumaInCatalog(t *testing.T) {
	k, ok := domain.TemplateByID("uptime-kuma")
	require.True(t, ok)
	v, _ := k.Version("")
	assert.Equal(t, domain.UptimeKumaImage, v.Image)
	assert.NotEmpty(t, v.Image)
	// Ouvert : plus annoncé « Bientôt ».
	_, announced := addonsDomain.UpcomingByID("uptime-kuma")
	assert.False(t, announced)
}

func TestGrafanaTemplate(t *testing.T) {
	g := domain.Grafana
	assert.True(t, g.Database.Managed())
	assert.Equal(t, "1Gi", g.Database.Disk)
	assert.Equal(t, "/_bisorun/setup?bisorun_setup=", g.SetupPath)
	assert.Equal(t, "/_bisorun/health", g.HealthPath)
	assert.EqualValues(t, 472, g.RunAsUser)
	assert.Equal(t, "/var/lib/grafana", g.DiskPath)
	env, secrets := g.Wire(domain.Wiring{DatabaseHost: "tableaux-db-rw:5432", DatabaseUser: "app", DatabaseName: "app",
		DatabasePassword: "pw", PublicURL: "https://tableaux-ab12cd.apps.example.com",
		Generated: map[string]string{"BISORUN_SETUP_TOKEN": "jeton"}})
	assert.Equal(t, "postgres", env["GF_DATABASE_TYPE"])
	assert.Equal(t, "tableaux-db-rw:5432", env["GF_DATABASE_HOST"])
	assert.Equal(t, "app", env["GF_DATABASE_NAME"])
	assert.Equal(t, "app", env["GF_DATABASE_USER"])
	assert.Equal(t, "require", env["GF_DATABASE_SSL_MODE"])
	assert.Equal(t, "https://tableaux-ab12cd.apps.example.com/", env["GF_SERVER_ROOT_URL"])
	assert.Equal(t, "pw", secrets["GF_DATABASE_PASSWORD"])
	assert.Equal(t, "jeton", secrets["BISORUN_SETUP_TOKEN"])
	for k := range env {
		assert.NotContains(t, k, "PASSWORD", "mot de passe hors des variables en clair")
	}
	// Sans adresse publique : Grafana garde la sienne.
	env, _ = g.Wire(domain.Wiring{DatabaseHost: "db:5432", Generated: map[string]string{}})
	_, has := env["GF_SERVER_ROOT_URL"]
	assert.False(t, has)
}

func TestGrafanaInCatalog(t *testing.T) {
	g, ok := domain.TemplateByID("grafana")
	require.True(t, ok)
	v, _ := g.Version("")
	assert.Equal(t, domain.GrafanaImage, v.Image)
	assert.NotEmpty(t, v.Image)
	// Ouvert : plus annoncé « Bientôt ».
	_, announced := addonsDomain.UpcomingByID("grafana")
	assert.False(t, announced)
}

func TestVictoriaMetricsTemplate(t *testing.T) {
	v := domain.VictoriaMetrics
	assert.Empty(t, v.Database.Template, "aucune base d'application")
	assert.Equal(t, "/_bisorun/setup?bisorun_setup=", v.SetupPath)
	assert.Equal(t, "/_bisorun/health", v.HealthPath)
	assert.EqualValues(t, 1000, v.RunAsUser)
	assert.Equal(t, "/storage", v.DiskPath)
	env, secrets := v.Wire(domain.Wiring{Generated: map[string]string{"BISORUN_SETUP_TOKEN": "jeton"}})
	assert.Empty(t, env)
	assert.Equal(t, map[string]string{"BISORUN_SETUP_TOKEN": "jeton"}, secrets)
	// Quota : le conteneur et son disque, sans compagnon.
	small, _ := v.Size("")
	f := v.Footprint(small, "2Gi")
	assert.Equal(t, domain.Footprint{CPUm: 500, MemoryMi: 256, StorageMi: 2048}, f)
	got, ok := domain.TemplateByID("victoria-metrics")
	require.True(t, ok)
	ver, _ := got.Version("")
	assert.Equal(t, domain.VictoriaMetricsImage, ver.Image)
	assert.NotEmpty(t, ver.Image)
}

func TestCreateWithoutDatabase(t *testing.T) {
	saved := domain.Catalog
	vm := domain.VictoriaMetrics
	vm.Versions = []domain.Version{{ID: "1.157", Image: "ghcr.io/betorun/victoria-metrics:test"}}
	domain.Catalog = append(append([]domain.Template{}, saved...), vm)
	t.Cleanup(func() { domain.Catalog = saved })

	s, repo, w, d := newTestService()
	v, err := s.Create(context.Background(), uuid.New(), domain.CreateAppRequest{Template: "victoria-metrics", Name: "metriques"}, "user:1")
	require.NoError(t, err)
	assert.Empty(t, d.created, "aucune base créée")
	require.Len(t, w.deployed, 1)
	for _, c := range w.deployed {
		assert.Empty(t, c.WaitFor)
		assert.Equal(t, "/storage", c.DiskPath)
		assert.Empty(t, c.Env)
	}
	require.Len(t, repo.apps, 1)
	for _, a := range repo.apps {
		assert.Nil(t, a.AddonID)
		assert.Nil(t, a.DatabaseID)
	}
	for _, p := range v.Parts {
		assert.NotEqual(t, "database", p.Role)
	}
}

func TestChatwootInCatalog(t *testing.T) {
	c, ok := domain.TemplateByID("chatwoot")
	require.True(t, ok)
	v, _ := c.Version("")
	assert.Equal(t, domain.ChatwootImage, v.Image)
	require.NotNil(t, c.Cache)
}

func TestCreateChecksRoomFirst(t *testing.T) {
	saved := domain.Catalog
	c := domain.Chatwoot
	c.Versions = []domain.Version{{ID: "4.20", Image: "ghcr.io/betorun/chatwoot:test"}}
	domain.Catalog = append(append([]domain.Template{}, saved...), c)
	t.Cleanup(func() { domain.Catalog = saved })

	s, repo, w, d := newTestService()
	// Projet par défaut où tourne déjà un Odoo (1 000 m) : 1 000 m libres.
	w.room = &domain.Footprint{CPUm: 1000, MemoryMi: 3072, StorageMi: 6144}
	_, err := s.Create(context.Background(), uuid.New(), domain.CreateAppRequest{Template: "chatwoot", Name: "support"}, "user:1")
	assert.ErrorIs(t, err, domain.ErrNoCPU)
	assert.Empty(t, d.created, "rien créé avant le contrôle")
	assert.Empty(t, w.deployed)
	assert.Empty(t, repo.apps)

	// Assez de CPU, disque trop grand.
	w.room = &domain.Footprint{CPUm: 4000, MemoryMi: 8192, StorageMi: 2048}
	_, err = s.Create(context.Background(), uuid.New(), domain.CreateAppRequest{Template: "chatwoot", Name: "support", Disk: "5Gi"}, "user:1")
	assert.ErrorIs(t, err, domain.ErrNoStorage)

	// La liste donne la place libre à la console.
	list, err := s.List(context.Background(), uuid.New())
	require.NoError(t, err)
	require.NotNil(t, list.Room)
	assert.Equal(t, int64(4000), list.Room.CPUm)
}

func TestCatalogNeeds(t *testing.T) {
	s, _, _, _ := newTestService()
	for _, tpl := range s.Catalog() {
		for _, sz := range tpl.Sizes {
			require.NotNil(t, sz.Need, tpl.ID)
		}
	}
	wp, _ := domain.TemplateByID("wordpress")
	small, _ := wp.Size("small")
	// Site 500 m + MariaDB 250 m + cron 200 m ; 512 + 256 + 64 Mi ; 2 Gi + 1 Gi.
	assert.Equal(t, domain.Footprint{CPUm: 950, MemoryMi: 832, StorageMi: 3072}, wp.Footprint(small, "2Gi"))
	cw := domain.Chatwoot
	cs, _ := cw.Size("small")
	// Site 1 500 m + Valkey 250 m ; base gérée hors quota.
	assert.Equal(t, domain.Footprint{CPUm: 1750, MemoryMi: 1792, StorageMi: 3072}, cw.Footprint(cs, "2Gi"))
	assert.Nil(t, domain.Catalog[0].Sizes[0].Need, "le catalogue du code n'est pas modifié")
}
