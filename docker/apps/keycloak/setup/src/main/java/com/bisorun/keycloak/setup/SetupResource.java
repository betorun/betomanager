package com.bisorun.keycloak.setup;

import jakarta.ws.rs.Consumes;
import jakarta.ws.rs.FormParam;
import jakarta.ws.rs.GET;
import jakarta.ws.rs.POST;
import jakarta.ws.rs.Path;
import jakarta.ws.rs.Produces;
import jakarta.ws.rs.QueryParam;
import jakarta.ws.rs.core.MediaType;
import jakarta.ws.rs.core.Response;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.Locale;
import java.util.regex.Pattern;

import org.keycloak.Config;
import org.keycloak.models.AdminRoles;
import org.keycloak.models.KeycloakSession;
import org.keycloak.models.ModelException;
import org.keycloak.models.RealmModel;
import org.keycloak.models.RoleModel;
import org.keycloak.models.UserCredentialModel;
import org.keycloak.models.UserModel;

/**
 * Mise en service de Keycloak sur Bisorun (ADR 0023) : le client choisit
 * l'identifiant et le mot de passe du premier administrateur. Bisorun ne
 * connaît jamais ce mot de passe.
 *
 * <p>Ouverte seulement avec le jeton de la console (BISORUN_SETUP_TOKEN) et
 * tant que le realm master n'a aucun utilisateur ; refermée pour toujours
 * ensuite.
 */
public class SetupResource {
    static final String TOKEN_ENV = "BISORUN_SETUP_TOKEN";
    static final int MIN_PASSWORD = 12;
    static final int MAX_PASSWORD = 256;
    static final Pattern USERNAME = Pattern.compile("^[a-z0-9][a-z0-9._@-]{2,63}$");
    /** Une seule mise en service à la fois (une instance par application). */
    private static final Object LOCK = new Object();

    private static final String STYLE = """
        body{font-family:system-ui,-apple-system,Segoe UI,Roboto,sans-serif;background:#f6f6f7;color:#1c1c1e;margin:0}
        main{max-width:460px;margin:48px auto;background:#fff;border-radius:12px;padding:32px;box-shadow:0 1px 3px rgba(0,0,0,.08)}
        h1{font-size:20px;margin:0 0 6px}p{line-height:1.5;color:#55555a;font-size:14px}
        label{display:block;font-size:13px;font-weight:600;margin:16px 0 6px}
        input{width:100%;box-sizing:border-box;padding:10px 12px;border:1px solid #d0d0d5;border-radius:8px;font-size:15px}
        button,a.btn{display:inline-block;margin-top:24px;background:#7A1F3D;color:#fff;border:0;border-radius:8px;padding:11px 18px;font-size:15px;text-decoration:none;cursor:pointer}
        .err{background:#fdecec;color:#8a1c1c;border-radius:8px;padding:10px 12px;font-size:14px}
        .en{color:#8a8a90;font-weight:400}
        """;

    private final KeycloakSession session;

    public SetupResource(KeycloakSession session) {
        this.session = session;
    }

    @GET
    @Path("")
    @Produces(MediaType.TEXT_HTML)
    public Response form(@QueryParam("bisorun_setup") String token) {
        Response refused = check(token);
        if (refused != null) {
            return refused;
        }
        return page(form(token, "", null), 200);
    }

    @POST
    @Path("")
    @Consumes(MediaType.APPLICATION_FORM_URLENCODED)
    @Produces(MediaType.TEXT_HTML)
    public Response submit(@FormParam("bisorun_setup") String token,
                           @FormParam("username") String username,
                           @FormParam("password") String password,
                           @FormParam("confirm") String confirm) {
        synchronized (LOCK) {
            Response refused = check(token);
            if (refused != null) {
                return refused;
            }
            String user = username == null ? "" : username.trim().toLowerCase(Locale.ROOT);
            String error = validate(user, password, confirm);
            if (error != null) {
                return page(form(token, user, error), 400);
            }
            RealmModel realm = session.getContext().getRealm();
            try {
                UserModel u = session.users().addUser(realm, user);
                u.setEnabled(true);
                u.credentialManager().updateCredential(UserCredentialModel.password(password, false));
                RoleModel admin = realm.getRole(AdminRoles.ADMIN);
                if (admin == null) {
                    throw new ModelException("admin role missing");
                }
                u.grantRole(admin);
            } catch (ModelException e) {
                session.getTransactionManager().setRollbackOnly();
                return page(form(token, user,
                    "Mot de passe refusé par la politique de Keycloak. <span class='en'>Password rejected by the Keycloak policy.</span>"), 400);
            }
            return page("<h1>Keycloak est prêt <span class='en'>· Keycloak is ready</span></h1>"
                + "<p>L'administrateur <strong>" + esc(user) + "</strong> est créé. Connectez-vous à la console d'administration."
                + "<br><span class='en'>The administrator has been created. Sign in to the admin console.</span></p>"
                + "<a class='btn' href='/admin/master/console/'>Console d'administration · Admin console</a>", 200);
        }
    }

    /** null si la page peut s'ouvrir ; sinon la réponse de refus. */
    private Response check(String token) {
        RealmModel realm = session.getContext().getRealm();
        if (realm == null || !Config.getAdminRealm().equals(realm.getName())) {
            return Response.status(404).build();
        }
        if (!tokenOk(token)) {
            return page("<h1>Accès refusé <span class='en'>· Access denied</span></h1>"
                + "<p>Ouvrez le lien de mise en service donné par la console Bisorun."
                + "<br><span class='en'>Open the setup link given by the Bisorun console.</span></p>", 403);
        }
        if (session.users().getUsersCount(realm) > 0) {
            return page("<h1>Mise en service déjà faite <span class='en'>· Setup already done</span></h1>"
                + "<p>Un administrateur existe déjà. Connectez-vous à la console d'administration."
                + "<br><span class='en'>An administrator already exists. Sign in to the admin console.</span></p>"
                + "<a class='btn' href='/admin/master/console/'>Console d'administration · Admin console</a>", 200);
        }
        return null;
    }

    static boolean tokenOk(String given) {
        String expected = System.getenv(TOKEN_ENV);
        if (expected == null || expected.isEmpty() || given == null) {
            return false;
        }
        return MessageDigest.isEqual(expected.getBytes(StandardCharsets.UTF_8), given.getBytes(StandardCharsets.UTF_8));
    }

    static String validate(String user, String password, String confirm) {
        if (!USERNAME.matcher(user).matches()) {
            return "Identifiant : 3 à 64 caractères, lettres minuscules, chiffres, . _ @ -."
                + " <span class='en'>Username: 3 to 64 characters, lowercase letters, digits, . _ @ -.</span>";
        }
        if (password == null || password.length() < MIN_PASSWORD || password.length() > MAX_PASSWORD) {
            return "Mot de passe : au moins " + MIN_PASSWORD + " caractères."
                + " <span class='en'>Password: at least " + MIN_PASSWORD + " characters.</span>";
        }
        if (!password.equals(confirm)) {
            return "Les deux mots de passe diffèrent. <span class='en'>The two passwords differ.</span>";
        }
        return null;
    }

    private static String form(String token, String user, String error) {
        return "<h1>Mise en service de Keycloak <span class='en'>· Keycloak setup</span></h1>"
            + "<p>Choisissez l'identifiant et le mot de passe du premier administrateur. Bisorun ne les connaît pas : gardez-les précieusement."
            + "<br><span class='en'>Choose the first administrator's username and password. Bisorun never knows them: keep them safe.</span></p>"
            + (error == null ? "" : "<p class='err' role='alert'>" + error + "</p>")
            + "<form method='post' autocomplete='off'>"
            + "<input type='hidden' name='bisorun_setup' value='" + esc(token) + "'>"
            + "<label for='username'>Identifiant <span class='en'>· Username</span></label>"
            + "<input id='username' name='username' required minlength='3' maxlength='64' autocomplete='username' value='" + esc(user) + "'>"
            + "<label for='password'>Mot de passe <span class='en'>· Password</span></label>"
            + "<input id='password' name='password' type='password' required minlength='" + MIN_PASSWORD + "' maxlength='" + MAX_PASSWORD + "' autocomplete='new-password'>"
            + "<label for='confirm'>Confirmation <span class='en'>· Confirm</span></label>"
            + "<input id='confirm' name='confirm' type='password' required minlength='" + MIN_PASSWORD + "' maxlength='" + MAX_PASSWORD + "' autocomplete='new-password'>"
            + "<button type='submit'>Créer l'administrateur · Create administrator</button>"
            + "</form>";
    }

    private static Response page(String body, int status) {
        String html = "<!DOCTYPE html><html lang='fr'><head><meta charset='utf-8'>"
            + "<meta name='viewport' content='width=device-width,initial-scale=1'>"
            + "<meta name='robots' content='noindex'>"
            + "<title>Mise en service · Setup</title><style>" + STYLE + "</style></head><body><main>"
            + body + "</main></body></html>";
        return Response.status(status)
            .type(MediaType.TEXT_HTML_TYPE.withCharset("utf-8"))
            .header("Cache-Control", "no-store")
            .header("X-Frame-Options", "DENY")
            .header("Referrer-Policy", "no-referrer")
            .header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
            .entity(html)
            .build();
    }

    static String esc(String s) {
        if (s == null) {
            return "";
        }
        StringBuilder b = new StringBuilder(s.length());
        for (char c : s.toCharArray()) {
            switch (c) {
                case '&' -> b.append("&amp;");
                case '<' -> b.append("&lt;");
                case '>' -> b.append("&gt;");
                case '"' -> b.append("&quot;");
                case '\'' -> b.append("&#39;");
                default -> b.append(c);
            }
        }
        return b.toString();
    }
}
