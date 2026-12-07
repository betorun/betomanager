-- Applications web connues (ADR 0004 de Bisonet) : le lien d'un e-mail mène à
-- l'application d'où la demande est partie, et l'application de l'inscription
-- est gardée sur le compte ('' : compte d'avant ce changement).
ALTER TABLE auth_email_tokens ADD COLUMN IF NOT EXISTS app VARCHAR(32) NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS signup_app VARCHAR(32) NOT NULL DEFAULT '';
