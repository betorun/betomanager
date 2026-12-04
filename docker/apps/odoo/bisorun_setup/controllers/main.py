"""Page /bisorun/setup : le client choisit son entreprise, son identifiant et
son mot de passe. Ouverte seulement avec le jeton de la console Bisorun
(BISORUN_SETUP_TOKEN) et tant que la mise en service n'est pas faite."""
import hmac
import os
import re
from html import escape

from odoo import http
from odoo.http import request

PENDING = "bisorun.setup_pending"
EMAIL_RE = re.compile(r"^[^@\s]+@[^@\s]+\.[^@\s]+$")
MIN_PASSWORD = 10

STYLE = """
body{font-family:system-ui,-apple-system,Segoe UI,Roboto,sans-serif;background:#f6f6f7;color:#1c1c1e;margin:0}
main{max-width:460px;margin:48px auto;background:#fff;border-radius:12px;padding:32px;box-shadow:0 1px 3px rgba(0,0,0,.08)}
h1{font-size:20px;margin:0 0 6px}p{line-height:1.5;color:#55555a;font-size:14px}
label{display:block;font-size:13px;font-weight:600;margin:16px 0 6px}
input,select{width:100%;box-sizing:border-box;padding:10px 12px;border:1px solid #d0d0d5;border-radius:8px;font-size:15px}
button,a.btn{display:inline-block;margin-top:24px;background:#7A1F3D;color:#fff;border:0;border-radius:8px;padding:11px 18px;font-size:15px;text-decoration:none;cursor:pointer}
.err{background:#fdecec;color:#8a1c1c;border-radius:8px;padding:10px 12px;font-size:14px}
.en{color:#8a8a90;font-weight:400}
"""


def _page(body, status=200):
    html = (
        '<!DOCTYPE html><html lang="fr"><head><meta charset="utf-8">'
        '<meta name="viewport" content="width=device-width,initial-scale=1">'
        '<meta name="robots" content="noindex">'
        "<title>Mise en service · Setup</title><style>%s</style></head><body><main>%s</main></body></html>"
    ) % (STYLE, body)
    return request.make_response(html, headers=[
        ("Content-Type", "text/html; charset=utf-8"),
        ("Cache-Control", "no-store"),
        ("X-Frame-Options", "DENY"),
        ("Referrer-Policy", "no-referrer"),
    ], status=status)


def _token_ok(given):
    expected = os.environ.get("BISORUN_SETUP_TOKEN", "")
    return bool(expected) and isinstance(given, str) and hmac.compare_digest(expected, given)


class BisorunSetup(http.Controller):
    @http.route("/bisorun/setup", type="http", auth="public", methods=["GET", "POST"], csrf=False, sitemap=False)
    def setup(self, **kw):
        token = kw.get("bisorun_setup", "")
        if not _token_ok(token):
            return _page(
                "<h1>Accès refusé <span class='en'>· Access denied</span></h1>"
                "<p>Ouvrez le lien de mise en service donné par la console Bisorun."
                "<br><span class='en'>Open the setup link given by the Bisorun console.</span></p>",
                status=403,
            )
        env = request.env(su=True)
        params = env["ir.config_parameter"]
        if not params.get_bool(PENDING):
            return _page(
                "<h1>Mise en service déjà faite <span class='en'>· Already set up</span></h1>"
                "<p>Connectez-vous avec le compte choisi.<br><span class='en'>Sign in with the account you chose.</span></p>"
                "<a class='btn' href='/web/login'>Se connecter · Sign in</a>"
            )

        values = {k: (kw.get(k) or "").strip() for k in ("company", "name", "login", "lang")}
        error = ""
        if request.httprequest.method == "POST":
            password = kw.get("password") or ""
            if not values["company"] or not values["name"]:
                error = "Indiquez le nom de l'entreprise et le vôtre. · Enter the company name and yours."
            elif not EMAIL_RE.match(values["login"]):
                error = "Adresse e-mail invalide. · Invalid email address."
            elif len(password) < MIN_PASSWORD:
                error = "Mot de passe : %d caractères au moins. · Password: at least %d characters." % (MIN_PASSWORD, MIN_PASSWORD)
            elif password != (kw.get("confirm") or ""):
                error = "Les deux mots de passe diffèrent. · The two passwords differ."
            else:
                lang = "fr_FR" if values["lang"] != "en_US" else "en_US"
                env["res.lang"]._activate_lang(lang)
                env.ref("base.main_company").write({"name": values["company"], "email": values["login"]})
                admin = env.ref("base.user_admin")
                admin.write({"name": values["name"], "login": values["login"], "email": values["login"], "lang": lang})
                admin.write({"password": password})
                params.set_bool(PENDING, False)
                return _page(
                    "<h1>Odoo est prêt <span class='en'>· Odoo is ready</span></h1>"
                    "<p>Connectez-vous avec <strong>%s</strong> et le mot de passe choisi. Bisorun ne le connaît pas."
                    "<br><span class='en'>Sign in with <strong>%s</strong> and your password. Bisorun does not know it.</span></p>"
                    "<a class='btn' href='/web/login'>Se connecter · Sign in</a>" % (escape(values["login"]), escape(values["login"]))
                )

        sel = lambda v: " selected" if values["lang"] == v else ""
        return _page(
            "<h1>Mise en service d'Odoo <span class='en'>· Odoo setup</span></h1>"
            "<p>Choisissez le compte administrateur. Bisorun ne connaît jamais votre mot de passe."
            "<br><span class='en'>Choose the administrator account. Bisorun never knows your password.</span></p>"
            + ("<p class='err' role='alert'>%s</p>" % escape(error) if error else "")
            + "<form method='post' action='/bisorun/setup' autocomplete='off'>"
            "<input type='hidden' name='bisorun_setup' value='%s'>" % escape(token)
            + "<label for='company'>Entreprise <span class='en'>· Company</span></label>"
            "<input id='company' name='company' required maxlength='120' value='%s'>" % escape(values["company"])
            + "<label for='name'>Votre nom <span class='en'>· Your name</span></label>"
            "<input id='name' name='name' required maxlength='120' value='%s'>" % escape(values["name"])
            + "<label for='login'>E-mail (identifiant) <span class='en'>· Email (login)</span></label>"
            "<input id='login' name='login' type='email' required maxlength='254' value='%s'>" % escape(values["login"])
            + "<label for='password'>Mot de passe <span class='en'>· Password</span></label>"
            "<input id='password' name='password' type='password' required minlength='%d' autocomplete='new-password'>" % MIN_PASSWORD
            + "<label for='confirm'>Confirmation <span class='en'>· Confirm</span></label>"
            "<input id='confirm' name='confirm' type='password' required minlength='%d' autocomplete='new-password'>" % MIN_PASSWORD
            + "<label for='lang'>Langue <span class='en'>· Language</span></label>"
            "<select id='lang' name='lang'><option value='fr_FR'%s>Français</option><option value='en_US'%s>English</option></select>"
            % (sel("fr_FR") or (" selected" if not values["lang"] else ""), sel("en_US"))
            + "<button type='submit'>Terminer · Finish</button></form>"
        )
