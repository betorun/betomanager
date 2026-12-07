package services

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// Applications web (ADR 0004 de Bisonet) : la console et le réseau privé
// partagent le compte Bisorun. Une demande (inscription, mot de passe
// oublié, Google/GitHub, SSO) nomme son application ; le lien de l'e-mail ou
// l'adresse de retour du fournisseur est celle de cette application, prise
// dans la configuration : aucune adresse n'est lue dans la requête.

// AppConsole : application console (frontend.url).
const AppConsole = "console"

// ErrUnknownApp : application absente de frontend.apps.
var ErrUnknownApp = errors.New("unknown application")

// FrontendApp : une application web connue.
type FrontendApp struct {
	// BaseURL : adresse publique, sans « / » final.
	BaseURL string
	// Name : nom affiché en tête des e-mails ("" : Bisorun).
	Name string
}

// brandDefault : nom affiché en tête des e-mails de la console.
const brandDefault = "Bisorun"

// newApps : applications de la configuration ; la console vaut
// frontendBaseURL si elle n'y figure pas.
func newApps(apps map[string]FrontendApp, consoleURL string) map[string]FrontendApp {
	out := map[string]FrontendApp{}
	for name, app := range apps {
		name = strings.ToLower(strings.TrimSpace(name))
		app.BaseURL = strings.TrimRight(strings.TrimSpace(app.BaseURL), "/")
		app.Name = strings.TrimSpace(app.Name)
		if name != "" && app.BaseURL != "" {
			out[name] = app
		}
	}
	if _, ok := out[AppConsole]; !ok {
		if consoleURL = strings.TrimRight(strings.TrimSpace(consoleURL), "/"); consoleURL != "" {
			out[AppConsole] = FrontendApp{BaseURL: consoleURL}
		}
	}
	return out
}

// resolveApp : nom de l'application d'une requête ("" : application par
// défaut) ; une application inconnue est refusée.
func (s *service) resolveApp(name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		name = s.defaultApp
	}
	// La console est toujours connue, même sans adresse (amorçage, CLI).
	if _, ok := s.apps[name]; !ok && name != AppConsole {
		return "", fmt.Errorf("%w: %q", ErrUnknownApp, name)
	}
	return name, nil
}

// appBase : adresse de l'application ; une application inconnue (jeton
// émis avant un retrait de la configuration) mène à l'application par
// défaut, puis à la console.
func (s *service) appBase(app string) string {
	for _, name := range []string{app, s.defaultApp, AppConsole} {
		if a, ok := s.apps[name]; ok {
			return a.BaseURL
		}
	}
	return strings.TrimRight(s.frontendBaseURL, "/")
}

// appBrand : nom en tête des e-mails de l'application.
func (s *service) appBrand(app string) string {
	if a, ok := s.apps[app]; ok && a.Name != "" {
		return a.Name
	}
	return brandDefault
}

// appLink : lien vers une page de l'application, avec un jeton éventuel.
func (s *service) appLink(app, page, token string) string {
	base := s.appBase(app)
	if token == "" {
		return base + page
	}
	return fmt.Sprintf("%s%s?token=%s", base, page, url.QueryEscape(token))
}

// AppOrigins : origines (schéma, hôte, port) des applications autres que la
// console, triées : passkeys acceptées depuis ces pages (RPOrigins) et
// fichier /.well-known/webauthn de la console (related origin requests).
func AppOrigins(apps map[string]FrontendApp, consoleURL string) []string {
	console := origin(consoleURL)
	seen := map[string]bool{}
	var out []string
	for _, app := range newApps(apps, consoleURL) {
		if o := origin(app.BaseURL); o != "" && o != console && !seen[o] {
			seen[o] = true
			out = append(out, o)
		}
	}
	slices.Sort(out)
	return out
}

// PasskeyRelatedOrigins : voir Service.
func (s *service) PasskeyRelatedOrigins() []string {
	out := AppOrigins(s.apps, s.frontendBaseURL)
	if out == nil {
		out = []string{}
	}
	return out
}

func origin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
