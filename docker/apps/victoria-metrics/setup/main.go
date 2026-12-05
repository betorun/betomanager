// bisorun-vm : point d'entrée de l'image VictoriaMetrics de Bisorun (ADR 0023).
//
// VictoriaMetrics n'a pas de comptes : ce programme le lance sur
// 127.0.0.1:8428 et relaie le port 8080 vers lui en exigeant une
// authentification Basic. Les identifiants sont générés DANS le conteneur
// sur /_bisorun/setup (jeton de la console) et affichés une seule fois ;
// seule leur empreinte SHA-256 est gardée sur le disque (mot de passe
// aléatoire de 256 bits : une empreinte rapide suffit). La même page les
// régénère si le client les perd (l'ancien mot de passe cesse aussitôt de
// fonctionner). Sans identifiants : tout est fermé, sauf la sonde.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	vmAddr     = "127.0.0.1:8428"
	listenAddr = ":8080"
	userName   = "metrics"
)

var (
	storage  = envOr("BISORUN_STORAGE", "/storage")
	authFile = filepath.Join(storage, ".bisorun-auth")
	mu       sync.RWMutex
	current  *creds // nil : pas encore d'identifiants
)

type creds struct {
	User string `json:"user"`
	Hash string `json:"sha256"` // hex
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func load() {
	b, err := os.ReadFile(authFile)
	if err != nil {
		return
	}
	var c creds
	if json.Unmarshal(b, &c) == nil && c.User != "" && len(c.Hash) == 64 {
		current = &c
	}
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("bisorun-vm: ")
	token := os.Getenv("BISORUN_SETUP_TOKEN")
	clean := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "BISORUN_SETUP_TOKEN=") {
			clean = append(clean, kv)
		}
	}
	load()

	// Les drapeaux de la ligne de commande priment sur l'environnement :
	// le client règle le reste par des variables VM_<drapeau> (points
	// remplacés par des soulignés), jamais l'adresse d'écoute ni le disque.
	cmd := exec.Command("/usr/local/bin/victoria-metrics",
		"-envflag.enable", "-envflag.prefix=VM_",
		"-httpListenAddr="+vmAddr,
		"-storageDataPath="+filepath.Join(storage, "data"),
	)
	cmd.Env, cmd.Stdout, cmd.Stderr = clean, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		log.Fatalf("démarrage de VictoriaMetrics : %v", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	target, _ := url.Parse("http://" + vmAddr)
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.FlushInterval = 100 * time.Millisecond // exports en flux
	mux := http.NewServeMux()
	mux.HandleFunc("/_bisorun/health", health)
	mux.HandleFunc("/_bisorun/setup", func(w http.ResponseWriter, r *http.Request) { setup(w, r, token) })
	mux.Handle("/", authenticated(proxy))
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
		log.Printf("VictoriaMetrics s'est arrêté : %v", err)
		os.Exit(1)
	}
}

func health(w http.ResponseWriter, _ *http.Request) {
	c := http.Client{Timeout: 3 * time.Second}
	res, err := c.Get("http://" + vmAddr + "/health")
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

func authenticated(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.RLock()
		c := current
		mu.RUnlock()
		u, p, ok := r.BasicAuth()
		if c != nil && ok {
			sum := sha256.Sum256([]byte(p))
			want, _ := hex.DecodeString(c.Hash)
			uOK := subtle.ConstantTimeCompare([]byte(u), []byte(c.User))
			pOK := subtle.ConstantTimeCompare(sum[:], want)
			if uOK&pOK == 1 {
				r.Header.Del("Authorization")
				next.ServeHTTP(w, r)
				return
			}
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="VictoriaMetrics", charset="UTF-8"`)
		w.Header().Set("Cache-Control", "no-store")
		if c == nil {
			http.Error(w, "Installation en cours : créez les identifiants depuis la console Bisorun.", http.StatusUnauthorized)
			return
		}
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
	})
}

var page = template.Must(template.New("p").Parse(`<!doctype html><html lang="fr"><meta charset="utf-8">
<meta name="viewport" content="width=device-width"><title>VictoriaMetrics : identifiants</title>
<body style="font-family:system-ui,sans-serif;max-width:40rem;margin:3rem auto;padding:0 1rem;color:#222;line-height:1.45">
<h1 style="font-size:1.3rem">VictoriaMetrics : identifiants d'accès</h1>
{{if .Password}}
<p><strong>Copiez le mot de passe maintenant : il ne sera plus jamais affiché.</strong> Bisorun ne le connaît pas.</p>
<table style="border-collapse:collapse">
<tr><td style="padding:.2rem .8rem .2rem 0">Adresse</td><td><code>{{.URL}}</code></td></tr>
<tr><td style="padding:.2rem .8rem .2rem 0">Identifiant</td><td><code>{{.User}}</code></td></tr>
<tr><td style="padding:.2rem .8rem .2rem 0">Mot de passe</td><td><code id="pw">{{.Password}}</code></td></tr>
</table>
<h2 style="font-size:1.05rem;margin-top:1.5rem">Dans Grafana</h2>
<p>Connexions &gt; Sources de données &gt; Prometheus : adresse ci-dessus, « Basic authentication » avec cet identifiant et ce mot de passe.</p>
<h2 style="font-size:1.05rem">Envoyer des métriques</h2>
<p>Prometheus, Grafana Alloy, vmagent ou OpenTelemetry (remote_write) :</p>
<pre style="background:#f4f4f4;padding:.6rem;overflow:auto">remote_write:
  - url: {{.URL}}/api/v1/write
    basic_auth:
      username: {{.User}}
      password: &lt;mot de passe&gt;</pre>
<p>Ou une ligne au format texte Prometheus :</p>
<pre style="background:#f4f4f4;padding:.6rem;overflow:auto">curl -u {{.User}}:&lt;mot de passe&gt; --data-binary 'commandes_total{boutique="dakar"} 42' {{.URL}}/api/v1/import/prometheus</pre>
{{else}}
{{if .Exists}}<p>Des identifiants existent déjà. En générer de nouveaux coupe aussitôt l'accès avec l'ancien mot de passe (Grafana, envois de métriques) : il faudra le remplacer partout.</p>
{{else}}<p>VictoriaMetrics est prêt. Générez l'identifiant et le mot de passe qui protègent l'accès à vos métriques.</p>{{end}}
<form method="post" action="/_bisorun/setup">
<input type="hidden" name="bisorun_setup" value="{{.Token}}">
{{if .Exists}}<p><label><input type="checkbox" name="replace" value="1" required> Je remplace le mot de passe actuel</label></p>{{end}}
<p><button type="submit">{{if .Exists}}Générer un nouveau mot de passe{{else}}Générer les identifiants{{end}}</button></p></form>
{{end}}
</body></html>`))

type view struct {
	Token, URL, User, Password string
	Exists                     bool
}

func render(w http.ResponseWriter, code int, v view) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(code)
	_ = page.Execute(w, v)
}

// publicURL : adresse vue par le client (https derrière le proxy du cluster).
func publicURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Host
	if h := r.Header.Get("X-Forwarded-Host"); h != "" {
		host = strings.TrimSpace(strings.Split(h, ",")[0])
	}
	return scheme + "://" + host
}

func setup(w http.ResponseWriter, r *http.Request, token string) {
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
	mu.Lock()
	defer mu.Unlock()
	exists := current != nil
	if r.Method != http.MethodPost {
		render(w, http.StatusOK, view{Token: given, Exists: exists})
		return
	}
	if exists && r.PostForm.Get("replace") != "1" {
		render(w, http.StatusUnprocessableEntity, view{Token: given, Exists: true})
		return
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	pw := base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(pw))
	c := creds{User: userName, Hash: hex.EncodeToString(sum[:])}
	b, _ := json.Marshal(c)
	tmp := authFile + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		log.Printf("identifiants : %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if err := os.Rename(tmp, authFile); err != nil {
		log.Printf("identifiants : %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	current = &c
	render(w, http.StatusOK, view{URL: publicURL(r), User: c.User, Password: pw})
}
