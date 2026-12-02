-- Retrait des anciens noms "platform.*" des permissions de l'exploitant
-- (ADR 0021 §11). Une clé restreinte à un ancien nom reçoit à la place
-- toutes les permissions qui le remplaçaient : exactement les droits que
-- l'alias lui donnait (dont les clés de watcher : platform.clusters.report
-- → clusters.clusters.report). Seule la liste "permissions" change.

WITH alias(old, new) AS (
  VALUES
    ('platform.assistance.breakglass', 'support.assistance.breakglass'),
    ('platform.assistance.request', 'support.assistance.request'),
    ('platform.billingAccounts.get', 'billing.customerAccounts.get'),
    ('platform.billingAccounts.update', 'billing.customerPayments.record'),
    ('platform.billingAccounts.update', 'billing.credits.grant'),
    ('platform.billingAccounts.update', 'billing.adjustments.create'),
    ('platform.billingAccounts.update', 'billing.paymentTerms.update'),
    ('platform.billingAccounts.update', 'billing.customerPlans.update'),
    ('platform.billingCatalogs.get', 'billing.priceCatalogs.get'),
    ('platform.billingCatalogs.update', 'billing.priceCatalogs.update'),
    ('platform.clusterKeys.create', 'clusters.agentKeys.create'),
    ('platform.clusterKeys.list', 'clusters.agentKeys.list'),
    ('platform.clusterKeys.revoke', 'clusters.agentKeys.revoke'),
    ('platform.clusterKeys.rotate', 'clusters.agentKeys.rotate'),
    ('platform.clusters.list', 'clusters.clusters.list'),
    ('platform.clusters.list', 'clusters.clusters.get'),
    ('platform.clusters.list', 'clusters.clusters.check'),
    ('platform.clusters.manage', 'clusters.clusters.create'),
    ('platform.clusters.manage', 'clusters.clusters.update'),
    ('platform.clusters.manage', 'clusters.clusters.delete'),
    ('platform.clusters.manage', 'clusters.clusters.setCredentials'),
    ('platform.clusters.manage', 'locations.regions.update'),
    ('platform.clusters.manage', 'network.clusterEgress.update'),
    ('platform.clusters.report', 'clusters.clusters.report'),
    ('platform.compute.get', 'compute.fleet.get'),
    ('platform.compute.manage', 'compute.fleet.reconcile'),
    ('platform.compute.manage', 'compute.providerMails.update'),
    ('platform.compute.manage', 'compute.customerVps.suspend'),
    ('platform.compute.manage', 'compute.customerVps.resume'),
    ('platform.compute.manage', 'compute.customerVps.setSmtp'),
    ('platform.compute.manage', 'compute.customerVps.unblockSpam'),
    ('platform.compute.manage', 'compute.customerVps.attach'),
    ('platform.compute.manage', 'compute.customerVps.terminate'),
    ('platform.compute.manage', 'compute.quotas.update'),
    ('platform.legal.manage', 'legal.documents.update'),
    ('platform.mailSuppressions.manage', 'mail.suppressions.update'),
    ('platform.operator.use', 'operator.agent.use'),
    ('platform.projects.setLimits', 'resourcemanager.projectQuotas.update'),
    ('platform.projects.setLimits', 'resourcemanager.projectAddons.update'),
    ('platform.projects.setLimits', 'resourcemanager.organizationQuotas.update'),
    ('platform.status.get', 'status.incidents.get'),
    ('platform.status.manage', 'status.incidents.manage'),
    ('platform.support.get', 'support.queue.get'),
    ('platform.support.manage', 'support.queue.manage'),
    ('platform.support.manage', 'support.macros.update')
),
rewritten AS (
  SELECT k.id,
         jsonb_agg(DISTINCT COALESCE(a.new, e.p) ORDER BY COALESCE(a.new, e.p)) AS perms
  FROM api_keys_v2 k
  CROSS JOIN LATERAL jsonb_array_elements_text(k.restrictions -> 'permissions') AS e(p)
  LEFT JOIN alias a ON a.old = e.p
  WHERE jsonb_typeof(k.restrictions -> 'permissions') = 'array'
  GROUP BY k.id
  HAVING bool_or(a.old IS NOT NULL)
)
UPDATE api_keys_v2 k
SET restrictions = jsonb_set(k.restrictions, '{permissions}', r.perms)
FROM rewritten r
WHERE k.id = r.id;
