-- Revue des accès (ADR 0021 §7.4) : dernière utilisation des permissions par
-- personne, lue sur 90 jours. Une seule instruction : CONCURRENTLY ne passe
-- pas dans une transaction, et l'écriture du journal n'est pas bloquée.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_audit_log_usage ON audit_log (principal, permission, at DESC) WHERE decision = 'ALLOW' AND permission <> '';
