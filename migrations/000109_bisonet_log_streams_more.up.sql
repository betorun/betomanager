-- Export du journal Bisonet (ADR 0031 de Bisonet, lot 4) : destinations
-- Splunk HEC, Datadog Logs, Axiom et Elasticsearch, en plus du webhook et
-- du S3. Réglages dans settings, jeton ou clé dans secrets_sealed.
ALTER TABLE bisonet_log_streams DROP CONSTRAINT bisonet_log_streams_destination_type_check;
ALTER TABLE bisonet_log_streams ADD CONSTRAINT bisonet_log_streams_destination_type_check
    CHECK (destination_type IN ('webhook', 's3', 'splunk', 'datadog', 'axiom', 'elasticsearch'));
