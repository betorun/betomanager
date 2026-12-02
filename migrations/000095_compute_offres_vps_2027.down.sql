-- Retour à l'état de 000057 pour les offres posées par 000095 (VPS-3 est
-- retiré s'il n'a jamais été commandé).
DELETE FROM compute_offers o WHERE o.code = 'VPS-3' AND o.updated_by = 'migration'
    AND NOT EXISTS (SELECT 1 FROM compute_vps v WHERE v.offer = o.code);
UPDATE compute_offers SET provider_plan_code = '', provider_price_cents = 0, coefficient_bp = 20000,
    specs = '{}', images = '{"ubuntu-24.04":"","debian-12":""}', updated_by = '', updated_at = NOW()
WHERE code IN ('VPS-1', 'VPS-2') AND updated_by = 'migration';
