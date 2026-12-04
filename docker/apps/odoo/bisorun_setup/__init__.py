import secrets

from . import controllers

PENDING = "bisorun.setup_pending"


def post_init(env):
    """Base neuve : l'administrateur (admin/admin) reçoit un mot de passe
    aléatoire que personne ne connaît ; la mise en service reste ouverte
    jusqu'à ce que le client choisisse le sien."""
    env.ref("base.user_admin").write({"password": secrets.token_urlsafe(48)})
    env["ir.config_parameter"].sudo().set_bool(PENDING, True)
