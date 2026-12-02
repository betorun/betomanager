DROP TABLE IF EXISTS platform_access_reviews;
-- Rôles des équipes : liaisons orphelines sans les équipes.
DELETE FROM iam_bindings b USING platform_teams t WHERE b.principal = 'group:' || t.id::text;
DROP TABLE IF EXISTS platform_team_members;
DROP TABLE IF EXISTS platform_teams;
