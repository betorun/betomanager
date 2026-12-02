-- Offres VPS sur la gamme OVH 2027 (décision du 2026-12-02) : trois
-- premiers plans, Ubuntu 24.04 seul pour commencer, coefficient ×1,6,
-- palier de 500. Prix fournisseur = prix mensuel OVH TTC (TVA 20 %), en
-- centimes : 4,49 € HT → 539 ; 8,49 € HT → 1019 ; 12,24 € HT → 1469.
-- Une offre déjà réglée par l'équipe (référence renseignée) n'est pas touchée.
INSERT INTO compute_offers (code, name, provider_plan_code, provider_price_cents, coefficient_bp, round_to,
                            specs, locations, images, public, position, updated_by, updated_at) VALUES
    ('VPS-1', 'VPS-1', 'vps-2027-model1', 539, 16000, 500,
     '{"vcpu":2,"memory_gb":4,"disk_gb":40,"bandwidth_mbps":500}', '["gra","rbx","sbg"]',
     '{"ubuntu-24.04":"Ubuntu 24.04"}', TRUE, 1, 'migration', NOW()),
    ('VPS-2', 'VPS-2', 'vps-2027-model2', 1019, 16000, 500,
     '{"vcpu":4,"memory_gb":8,"disk_gb":75,"bandwidth_mbps":1000}', '["gra","rbx","sbg"]',
     '{"ubuntu-24.04":"Ubuntu 24.04"}', TRUE, 2, 'migration', NOW()),
    ('VPS-3', 'VPS-3', 'vps-2027-model3', 1469, 16000, 500,
     '{"vcpu":6,"memory_gb":12,"disk_gb":100,"bandwidth_mbps":2000}', '["gra","rbx","sbg"]',
     '{"ubuntu-24.04":"Ubuntu 24.04"}', TRUE, 3, 'migration', NOW())
ON CONFLICT (code) DO UPDATE SET
    provider_plan_code   = EXCLUDED.provider_plan_code,
    provider_price_cents = EXCLUDED.provider_price_cents,
    coefficient_bp       = EXCLUDED.coefficient_bp,
    round_to             = EXCLUDED.round_to,
    specs                = EXCLUDED.specs,
    locations            = EXCLUDED.locations,
    images               = EXCLUDED.images,
    public               = EXCLUDED.public,
    position             = EXCLUDED.position,
    updated_by           = EXCLUDED.updated_by,
    updated_at           = EXCLUDED.updated_at
WHERE compute_offers.provider_plan_code = '';
