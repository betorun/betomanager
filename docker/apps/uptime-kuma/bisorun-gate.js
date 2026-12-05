// Porte de mise en service d'Uptime Kuma (ADR 0023), chargée avant le
// serveur (node -r). Tant qu'aucun compte n'existe, Uptime Kuma laisse le
// premier venu créer l'administrateur (événement « setup » du socket) :
// tout est fermé sauf à qui ouvre le lien de la console
// (?bisorun_setup=<jeton>), qui reçoit un cookie signé. Une fois le compte
// créé, la porte s'efface. Sans jeton configuré : fermé (403).
"use strict";

const http = require("http");
const crypto = require("crypto");

const TOKEN = process.env.BISORUN_SETUP_TOKEN || "";
const COOKIE = "bisorun_setup";
const SIGNED = TOKEN ? crypto.createHmac("sha256", TOKEN).update("bisorun-setup").digest("hex") : "";

function same(a, b) {
    const x = Buffer.from(String(a));
    const y = Buffer.from(String(b));
    return x.length === y.length && crypto.timingSafeEqual(x, y);
}

function cookieOK(req) {
    if (!SIGNED) {
        return false;
    }
    for (const part of String(req.headers.cookie || "").split(";")) {
        const i = part.indexOf("=");
        if (i > 0 && part.slice(0, i).trim() === COOKIE && same(part.slice(i + 1).trim(), SIGNED)) {
            return true;
        }
    }
    return false;
}

// Un compte existe-t-il ? Lu dans la base (MariaDB de l'application), au plus
// une fois toutes les 2 s tant que la réponse est non ; oui est définitif.
let ready = false;
let checkedAt = 0;
let pending = null;

async function lookup() {
    const mysql = require("/app/node_modules/mysql2/promise");
    const c = await mysql.createConnection({
        host: process.env.UPTIME_KUMA_DB_HOSTNAME,
        port: Number(process.env.UPTIME_KUMA_DB_PORT || 3306),
        user: process.env.UPTIME_KUMA_DB_USERNAME,
        password: process.env.UPTIME_KUMA_DB_PASSWORD,
        database: process.env.UPTIME_KUMA_DB_NAME,
        connectTimeout: 3000,
    });
    try {
        const [ rows ] = await c.query("SELECT COUNT(*) AS n FROM `user`");
        return Number(rows[0].n) > 0;
    } finally {
        await c.end();
    }
}

function hasAccount() {
    if (ready) {
        return Promise.resolve(true);
    }
    if (pending) {
        return pending;
    }
    if (Date.now() - checkedAt < 2000) {
        return Promise.resolve(false);
    }
    pending = lookup()
        .then((v) => {
            ready = v;
            return v;
        })
        .catch(() => false) // base pas prête ou table pas encore créée
        .finally(() => {
            checkedAt = Date.now();
            pending = null;
        });
    return pending;
}

const PAGE = `<!doctype html><html lang="fr"><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Uptime Kuma</title><body style="font-family:system-ui,sans-serif;max-width:36rem;margin:4rem auto;padding:0 1rem;color:#222">
<h1 style="font-size:1.25rem">Installation en cours</h1>
<p>Pour créer le compte administrateur, ouvrez le lien d'installation depuis la console Bisorun (Services, puis « Terminer l'installation »).</p>
<p lang="en" style="color:#666">Setup in progress: open the installation link from the Bisorun console.</p></body></html>`;

function deny(res) {
    res.writeHead(403, { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store" });
    res.end(PAGE);
}

// Réponse de la porte ; null : laisser passer vers Uptime Kuma.
async function gate(req, res) {
    const url = new URL(req.url || "/", "http://x");
    if (url.pathname === "/_bisorun/health") {
        res.writeHead(200, { "Content-Type": "text/plain", "Cache-Control": "no-store" });
        res.end("ok");
        return true;
    }
    const given = url.searchParams.get("bisorun_setup");
    if (given !== null) {
        if (await hasAccount()) {
            res.writeHead(303, { Location: "/", "Cache-Control": "no-store" });
            res.end();
            return true;
        }
        if (!TOKEN || !same(given, TOKEN)) {
            deny(res);
            return true;
        }
        res.writeHead(303, {
            Location: "/setup",
            "Cache-Control": "no-store",
            "Set-Cookie": `${COOKIE}=${SIGNED}; Path=/; HttpOnly; Secure; SameSite=Strict; Max-Age=86400`,
        });
        res.end();
        return true;
    }
    if (cookieOK(req) || await hasAccount()) {
        return false;
    }
    deny(res);
    return true;
}

const emit = http.Server.prototype.emit;
http.Server.prototype.emit = function (event, req, resOrSocket, head) {
    if (event === "request") {
        gate(req, resOrSocket).then((handled) => {
            if (!handled) {
                emit.call(this, event, req, resOrSocket);
            }
        }, () => deny(resOrSocket));
        return true;
    }
    if (event === "upgrade") {
        // WebSocket : même règle, sans page (connexion fermée).
        Promise.resolve(cookieOK(req) || hasAccount()).then((ok) => {
            if (ok) {
                emit.call(this, event, req, resOrSocket, head);
            } else {
                resOrSocket.destroy();
            }
        }, () => resOrSocket.destroy());
        return true;
    }
    return emit.apply(this, arguments);
};
