# Mise en service d'Odoo sur Bisorun (ADR 0023).
{
    "name": "Bisorun : mise en service",
    "version": "1.0",
    "summary": "Choix du compte administrateur, protégé par le jeton de la console Bisorun",
    "category": "Hidden",
    "license": "LGPL-3",
    "depends": ["base", "web"],
    "post_init_hook": "post_init",
    "installable": True,
    "auto_install": False,
}
