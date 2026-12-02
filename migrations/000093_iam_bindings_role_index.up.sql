-- Liaisons par rôle (égalité et préfixe platform/roles/…) : titulaires d'un
-- rôle sur mesure, suppression d'un rôle, liaisons réservées de l'assistance
-- (rapprochement chaque minute). Une seule instruction (CONCURRENTLY).
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_iam_bindings_role ON iam_bindings (role text_pattern_ops);
