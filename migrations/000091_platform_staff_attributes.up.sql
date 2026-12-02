-- Attributs des personnes de l'équipe (ADR 0021 §8, lot 8) : pays de
-- résidence (ISO 3166-1 alpha-2, vide : non renseigné) et habilitations.
-- Le pays sert la contrainte constraints/operatorLocations des clients
-- (§9) : une personne sans pays n'entre chez aucun client qui la pose.
ALTER TABLE platform_staff ADD COLUMN IF NOT EXISTS location VARCHAR(2) NOT NULL DEFAULT '';
ALTER TABLE platform_staff ADD COLUMN IF NOT EXISTS clearances TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE platform_staff DROP CONSTRAINT IF EXISTS platform_staff_location_format;
ALTER TABLE platform_staff ADD CONSTRAINT platform_staff_location_format CHECK (location ~ '^([A-Z]{2})?$');
