-- Lot 8 (ADR 0021 §6, §9) : retour arrière du schéma seulement. Les choix
-- des clients (constraints/operatorLocations) et les rôles sur mesure ne
-- sont pas effacés : le code antérieur les ignore, et un nouvel « up » les
-- retrouve intacts.
ALTER TABLE platform_staff DROP CONSTRAINT IF EXISTS platform_staff_location_format;
ALTER TABLE platform_staff DROP COLUMN IF EXISTS clearances;
ALTER TABLE platform_staff DROP COLUMN IF EXISTS location;
