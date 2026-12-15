DELETE FROM bisonet_log_streams WHERE destination_type NOT IN ('webhook', 's3');
ALTER TABLE bisonet_log_streams DROP CONSTRAINT bisonet_log_streams_destination_type_check;
ALTER TABLE bisonet_log_streams ADD CONSTRAINT bisonet_log_streams_destination_type_check
    CHECK (destination_type IN ('webhook', 's3'));
