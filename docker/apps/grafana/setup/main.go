// bisorun-grafana : point d'entrée de l'image Grafana de Bisorun (ADR 0023).
//
// Grafana crée son administrateur au premier démarrage avec le mot de passe
// de l'environnement (admin/admin par défaut). Ici, ce mot de passe initial
// est tiré au hasard DANS le conteneur et gardé sur le disque (0600) : ni
// Bisorun ni personne ne le connaît. Le client choisit ensuite son
// identifiant et son mot de passe sur /_bisorun/setup, ouverte par le jeton
// de la console (BISORUN_SETUP_TOKEN) ; le mot de passe initial est alors
// effacé et la page se referme pour de bon.
//
// Le programme lance Grafana (127.0.0.1:3000) et relaie tout le reste du
// port 8080 vers lui (WebSocket de Grafana Live compris).
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"time"
)

const (
	grafanaAddr = "127.0.0.1:3000"
	listenAddr  = ":8080"
)

var (
	dataDir     = envOr("GF_PATHS_DATA", "/var/lib/grafana")
	initialFile = filepath.Join(dataDir, ".bisorun-initial-admin")
	doneFile    = filepath.Join(dataDir, ".bisorun-setup-done")
	loginRe     = regexp.MustCompile(`^[A-Za-z0-9._@-]{3,64}$`)
	mu          sync.Mutex // une mise en service à la fois
)

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// initialPassword : mot de passe initial (créé au premier démarrage).
func initialPassword() (string, error) {
	if b, err := os.ReadFile(initialFile); err == nil {
		return string(bytes.TrimSpace(b)), nil
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	pw := hex.EncodeToString(buf)
	if err := os.WriteFile(initialFile, []byte(pw), 0o600); err != nil {
		return "", err
	}
	return pw, nil
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("bisorun-grafana: ")
	env := os.Environ()
	// Le jeton de mise en service ne regarde pas Grafana.
	token := os.Getenv("BISORUN_SETUP_TOKEN")
	clean := env[:0:0]
	for _, kv := range env {
		if len(kv) >= 20 && kv[:20] == "BISORUN_SETUP_TOKEN=" {
			continue
		}
		clean = append(clean, kv)
	}
	clean = append(clean, "GF_SERVER_HTTP_ADDR=127.0.0.1", "GF_SERVER_HTTP_PORT=3000")
	if exists(doneFile) {
		// Administrateur choisi : Grafana ne recrée jamais de compte par défaut.
		clean = append(clean, "GF_SECURITY_DISABLE_INITIAL_ADMIN_CREATION=true")
	} else {
		if _, err := initialPassword(); err != nil {
			log.Fatalf("mot de passe initial : %v", err)
		}
		// Lu par /run.sh (variables en __FILE) : jamais dans les arguments.
		clean = append(clean, "GF_SECURITY_ADMIN_USER=admin", "GF_SECURITY_ADMIN_PASSWORD__FILE="+initialFile)
	}

	cmd := exec.Command("/run.sh")
	cmd.Env, cmd.Stdout, cmd.Stderr = clean, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		log.Fatalf("démarrage de Grafana : %v", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	target, _ := url.Parse("http://" + grafanaAddr)
	proxy := httputil.NewSingleHostReverseProxy(target)
	mux := http.NewServeMux()
	mux.HandleFunc("/_bisorun/health", health)
	mux.HandleFunc("/_bisorun/setup", func(w http.ResponseWriter, r *http.Request) { setup(w, r, token) })
	mux.Handle("/", proxy)
	srv := &http.Server{Addr: listenAddr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("écoute : %v", err)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	select {
	case s := <-sig:
		_ = cmd.Process.Signal(s)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-exited
	case err := <-exited:
		log.Printf("Grafana s'est arrêté : %v", err)
		os.Exit(1)
	}
}

func health(w http.ResponseWriter, _ *http.Request) {
	c := http.Client{Timeout: 3 * time.Second}
	res, err := c.Get("http://" + grafanaAddr + "/api/health")
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		http.Error(w, "starting", http.StatusServiceUnavailable)
		return
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		http.Error(w, "starting", http.StatusServiceUnavailable)
		return
	}
	_, _ = w.Write([]byte("ok"))
}

var page = template.Must(template.New("p").Parse(`<!doctype html><html lang="fr"><meta charset="utf-8">
<meta name="viewport" content="width=device-width"><title>Grafana : mise en service</title>
<body style="font-family:system-ui,sans-serif;max-width:30rem;margin:3rem auto;padding:0 1rem;color:#222">
<h1 style="font-size:1.3rem">Grafana : compte administrateur</h1>
{{if .Done}}<p>{{.Done}}</p>{{if .Link}}<p><a href="/login">Se connecter à Grafana</a></p>{{end}}
{{else}}{{if .Err}}<p style="color:#a00">{{.Err}}</p>{{end}}
<p>Choisissez l'identifiant et le mot de passe de l'administrateur. Bisorun ne les connaît jamais.</p>
<form method="post" action="/_bisorun/setup">
<input type="hidden" name="bisorun_setup" value="{{.Token}}">
<p><label>Identifiant<br><input name="login" value="{{.Login}}" required minlength="3" maxlength="64" autocomplete="username"></label></p>
<p><label>Mot de passe (12 caractères au moins)<br><input type="password" name="password" required minlength="12" autocomplete="new-password"></label></p>
<p><label>Confirmation<br><input type="password" name="confirm" required minlength="12" autocomplete="new-password"></label></p>
<p><button type="submit">Créer l'administrateur</button></p></form>{{end}}
</body></html>`))

type view struct {
	Token, Login, Err, Done string
	Link                    bool
}

func render(w http.ResponseWriter, code int, v view) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(code)
	_ = page.Execute(w, v)
}

func setup(w http.ResponseWriter, r *http.Request, token string) {
	if exists(doneFile) {
		render(w, http.StatusOK, view{Done: "La mise en service est déjà faite.", Link: true})
		return
	}
	given := r.URL.Query().Get("bisorun_setup")
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		given = r.PostForm.Get("bisorun_setup")
	}
	if token == "" || subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		render(w, http.StatusOK, view{Token: given})
		return
	}
	login, pw, confirm := r.PostForm.Get("login"), r.PostForm.Get("password"), r.PostForm.Get("confirm")
	v := view{Token: given, Login: login}
	switch {
	case !loginRe.MatchString(login):
		v.Err = "Identifiant : 3 à 64 caractères (lettres, chiffres, . _ @ -)."
	case len(pw) < 12:
		v.Err = "Le mot de passe doit faire au moins 12 caractères."
	case pw != confirm:
		v.Err = "Les deux mots de passe diffèrent."
	}
	if v.Err != "" {
		render(w, http.StatusUnprocessableEntity, v)
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if exists(doneFile) {
		render(w, http.StatusOK, view{Done: "La mise en service est déjà faite.", Link: true})
		return
	}
	if err := takeOver(login, pw); err != nil {
		log.Printf("mise en service : %v", err)
		v.Err = "Grafana n'a pas accepté la mise en service. Réessayez dans un instant."
		render(w, http.StatusBadGateway, v)
		return
	}
	render(w, http.StatusOK, view{Done: "L'administrateur est créé : Grafana est prêt.", Link: true})
}

// takeOver : l'administrateur initial (admin, mot de passe aléatoire) prend
// le mot de passe puis l'identifiant choisis ; le mot de passe initial est
// ensuite effacé.
func takeOver(login, pw string) error {
	initial, err := os.ReadFile(initialFile)
	if err != nil {
		return fmt.Errorf("mot de passe initial absent : %w", err)
	}
	ini := string(bytes.TrimSpace(initial))
	var me struct {
		ID int64 `json:"id"`
	}
	if err := call(http.MethodGet, "/api/user", "admin", ini, nil, &me); err != nil || me.ID == 0 {
		return fmt.Errorf("administrateur initial : %v", err)
	}
	id := fmt.Sprint(me.ID)
	if err := call(http.MethodPut, "/api/admin/users/"+id+"/password", "admin", ini, map[string]string{"password": pw}, nil); err != nil {
		return fmt.Errorf("mot de passe : %w", err)
	}
	if err := call(http.MethodPut, "/api/users/"+id, "admin", pw, map[string]string{"login": login, "email": "admin@localhost", "name": login}, nil); err != nil {
		return fmt.Errorf("identifiant : %w", err)
	}
	if err := os.WriteFile(doneFile, []byte(time.Now().UTC().Format(time.RFC3339)), 0o600); err != nil {
		return err
	}
	return os.Remove(initialFile)
}

func call(method, path, user, pass string, body, out any) error {
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, "http://"+grafanaAddr+path, rd)
	req.SetBasicAuth(user, pass)
	req.Header.Set("Content-Type", "application/json")
	c := http.Client{Timeout: 10 * time.Second}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s %s : %d", method, path, res.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(res.Body).Decode(out)
	}
	return nil
}
