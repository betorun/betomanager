-- Liaisons de l'exploitant (revue des accès, liste et passage horaire) :
-- index partiel au prédicat exact des requêtes. Une seule instruction.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_iam_bindings_platform ON iam_bindings (principal, resource_name) WHERE resource_name = 'platform' OR resource_name LIKE 'platform/%';
